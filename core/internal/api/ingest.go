package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/foroushyar/foroushyar/core/internal/queue"
)

type inboundInput struct {
	BusinessID        string
	ChannelID         string
	ExternalID        string
	ContactName       string
	Username          string
	Text              string
	Kind              string
	ExternalMessageID string
	IdempotencyKey    string
	Meta              map[string]any
}

type inboundResult struct {
	ConversationID string
	MessageID      string
	Seq            int64
	Status         string
	Inserted       bool
}

// ingestInbound stores an inbound message exactly once (deduplicated by the
// channel's external message id or client idempotency key) and enqueues an
// agent job only when the conversation is in bot mode. Re-delivery of the same
// webhook is safe: if the first attempt failed before enqueueing, the retry
// repairs the missing job.
func (s *Server) ingestInbound(ctx context.Context, in inboundInput) (inboundResult, error) {
	var res inboundResult
	if in.Kind == "" {
		in.Kind = "text"
	}
	if in.ContactName == "" {
		in.ContactName = "مشتری"
	}
	metaRaw, _ := json.Marshal(in.Meta)
	if len(metaRaw) == 0 || string(metaRaw) == "null" {
		metaRaw = []byte(`{}`)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, in.ChannelID+":"+in.ExternalID); err != nil {
		return res, err
	}
	var contactID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO contacts(id,business_id,channel_id,external_id,name,username) VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT (business_id,channel_id,external_id) DO UPDATE SET name=EXCLUDED.name, username=EXCLUDED.username
		RETURNING id`, uuid.NewString(), in.BusinessID, in.ChannelID, in.ExternalID, in.ContactName, in.Username).Scan(&contactID); err != nil {
		return res, err
	}
	var convID, status string
	err = tx.QueryRow(ctx, `SELECT id,status FROM conversations WHERE contact_id=$1 AND business_id=$2 AND status <> 'closed' ORDER BY created_at DESC LIMIT 1`, contactID, in.BusinessID).Scan(&convID, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		convID, status = uuid.NewString(), "bot"
		if _, err := tx.Exec(ctx, `INSERT INTO conversations(id,business_id,contact_id,channel_id,status,stage) VALUES($1,$2,$3,$4,'bot','new')`, convID, in.BusinessID, contactID, in.ChannelID); err != nil {
			return res, err
		}
	} else if err != nil {
		return res, err
	}

	msgID, seq := uuid.NewString(), int64(0)
	var extID, idemKey any
	if in.ExternalMessageID != "" {
		extID = in.ExternalMessageID
	}
	if in.IdempotencyKey != "" {
		idemKey = in.IdempotencyKey
	}
	insertSQL := `INSERT INTO messages(id,business_id,conversation_id,direction,sender,content,kind,external_message_id,idempotency_key,delivery_status,meta)
		VALUES($1,$2,$3,'inbound','customer',$4,$5,$6,$7,'sent',$8::jsonb)`
	switch {
	case in.ExternalMessageID != "":
		insertSQL += ` ON CONFLICT (business_id,external_message_id) WHERE external_message_id IS NOT NULL DO NOTHING`
	case in.IdempotencyKey != "":
		insertSQL += ` ON CONFLICT (business_id,idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`
	}
	insertSQL += ` RETURNING id,seq`
	err = tx.QueryRow(ctx, insertSQL, msgID, in.BusinessID, convID, in.Text, in.Kind, extID, idemKey, string(metaRaw)).Scan(&msgID, &seq)
	inserted := true
	if errors.Is(err, pgx.ErrNoRows) {
		inserted = false
		_ = tx.Rollback(ctx)
		// Fetch the already-stored message and make sure a job exists.
		lookup := `SELECT id,conversation_id,seq FROM messages WHERE business_id=$1 AND `
		var arg any
		if in.ExternalMessageID != "" {
			lookup += `external_message_id=$2`
			arg = in.ExternalMessageID
		} else {
			lookup += `idempotency_key=$2`
			arg = in.IdempotencyKey
		}
		if err := s.pool.QueryRow(ctx, lookup, in.BusinessID, arg).Scan(&msgID, &convID, &seq); err != nil {
			return res, err
		}
		_ = s.pool.QueryRow(ctx, `SELECT status FROM conversations WHERE id=$1 AND business_id=$2`, convID, in.BusinessID).Scan(&status)
		res = inboundResult{ConversationID: convID, MessageID: msgID, Seq: seq, Status: status, Inserted: false}
		if status == "bot" {
			var hasRun bool
			_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent_runs WHERE inbound_message_id=$1 AND business_id=$2)`, msgID, in.BusinessID).Scan(&hasRun)
			if !hasRun {
				if err := s.enqueueAgentJob(ctx, in.BusinessID, convID, msgID); err != nil {
					return res, err
				}
			}
		}
		return res, nil
	}
	if err != nil {
		return res, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE conversations SET last_inbound_at=now(), last_message_at=now(), follow_up_attempts=0, last_follow_up_at=NULL
		WHERE id=$1 AND business_id=$2`, convID, in.BusinessID); err != nil {
		return res, err
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	res = inboundResult{ConversationID: convID, MessageID: msgID, Seq: seq, Status: status, Inserted: inserted}
	if status == "bot" {
		if err := s.enqueueAgentJob(ctx, in.BusinessID, convID, msgID); err != nil {
			return res, err
		}
	}
	return res, nil
}

func (s *Server) enqueueAgentJob(ctx context.Context, businessID, conversationID, messageID string) error {
	return s.q.Enqueue(ctx, queue.Job{
		ID: uuid.NewString(), Type: queue.TypeProcessMessage, TenantID: businessID, ConversationID: conversationID, MessageID: messageID,
	})
}
