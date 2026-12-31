package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/foroushyar/foroushyar/core/internal/agentclient"
	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/channel"
	"github.com/foroushyar/foroushyar/core/internal/cryptoutil"
	"github.com/foroushyar/foroushyar/core/internal/jalali"
	"github.com/foroushyar/foroushyar/core/internal/queue"
)

const (
	voiceFallbackReply = "پیام صوتی شما دریافت شد، اما امکان تبدیل خودکار آن وجود ندارد. همکار ما به‌زودی پیام شما را بررسی می‌کند."
	autoHandoffReply   = "متأسفانه در پاسخ‌دهی خودکار مشکلی پیش آمد. همکاران ما به‌زودی گفتگو را بررسی می‌کنند و پاسخ می‌دهند."
	defaultFollowUpMsg = "سلام! 👋 اگر هنوز سوالی دارید یا می‌خواهید سفارش یا نوبت شما را نهایی کنیم، همین‌جا در خدمتم."
)

// StartWorkers launches queue consumers and the follow-up scheduler. The
// returned WaitGroup is useful for graceful shutdown in main.
func (s *Server) StartWorkers(ctx context.Context) *sync.WaitGroup {
	var wg sync.WaitGroup
	n := s.cfg.WorkerConcurrency
	if n < 1 {
		n = 1
	}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			consumer := fmt.Sprintf("worker-%d-%d", os.Getpid(), idx)
			if err := s.q.Consume(ctx, consumer, s.handleJob, s.handleDeadJob); err != nil {
				s.log.Error("queue consumer stopped", "error", err.Error(), "consumer", consumer)
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.followUpLoop(ctx)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.orderLoop(ctx)
	}()
	return &wg
}

// jobTimeout is the wall-clock budget for one queued job. It follows the agent
// timeout (AGENT_TIMEOUT) so slow LLM providers are not cut off mid-run.
func (s *Server) jobTimeout() time.Duration {
	if s.cfg.AgentTimeout <= 0 {
		return 10*time.Minute + 30*time.Second
	}
	return s.cfg.AgentTimeout + 30*time.Second
}

func (s *Server) handleJob(ctx context.Context, job queue.Job) error {
	ctx, cancel := context.WithTimeout(ctx, s.jobTimeout())
	defer cancel()
	var err error
	switch job.Type {
	case queue.TypeProcessMessage:
		err = s.processInboundMessage(ctx, job)
	case queue.TypeDeliverMessage:
		err = s.deliverStoredMessage(ctx, job.TenantID, job.MessageID)
	default:
		s.log.Warn("unknown job type ignored", "type", job.Type, "job_id", job.ID)
		return nil
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	s.metrics.queueJobs.WithLabelValues(job.Type, outcome).Inc()
	return err
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// claimRun makes processing idempotent per inbound message. It returns
// skip=true when another worker owns the run or it has already completed.
func (s *Server) claimRun(ctx context.Context, businessID, conversationID, inboundMessageID string) (runID string, existingReply *string, skip bool, err error) {
	newID := uuid.NewString()
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO agent_runs(id,business_id,conversation_id,inbound_message_id,status)
		VALUES($1,$2,$3,$4,'processing') ON CONFLICT (inbound_message_id) DO NOTHING`,
		newID, businessID, conversationID, inboundMessageID)
	if err != nil {
		return "", nil, false, err
	}
	if tag.RowsAffected() == 1 {
		return newID, nil, false, nil
	}
	var rid, status string
	var reply *string
	if err := s.pool.QueryRow(ctx, `SELECT id,status,reply_message_id FROM agent_runs WHERE inbound_message_id=$1 AND business_id=$2`, inboundMessageID, businessID).Scan(&rid, &status, &reply); err != nil {
		return "", nil, false, err
	}
	switch status {
	case "completed":
		return rid, reply, true, nil
	case "failed":
		tag, err := s.pool.Exec(ctx, `UPDATE agent_runs SET status='processing', error='', attempts=attempts+1, started_at=now(), finished_at=NULL WHERE id=$1 AND business_id=$2 AND status='failed'`, rid, businessID)
		if err != nil {
			return "", nil, false, err
		}
		if tag.RowsAffected() == 1 {
			return rid, nil, false, nil
		}
		return rid, reply, true, nil
	case "processing":
		// Reclaim a run abandoned by a crashed worker only after the job
		// timeout window, so a slow (but healthy) LLM call is never reclaimed.
		tag, err := s.pool.Exec(ctx, `UPDATE agent_runs SET attempts=attempts+1, started_at=now(), error='' WHERE id=$1 AND business_id=$2 AND status='processing' AND started_at < now() - ($3 * interval '1 second')`,
			rid, businessID, int(s.jobTimeout().Seconds()))
		if err != nil {
			return "", nil, false, err
		}
		if tag.RowsAffected() == 1 {
			return rid, nil, false, nil
		}
		return rid, reply, true, nil
	}
	return rid, reply, true, nil
}

// finalizeRun stores the agent reply and completes the run atomically. The
// unique idempotency key guarantees at most one agent reply per run.
func (s *Server) finalizeRun(ctx context.Context, runID, businessID, conversationID, content, provider, model string, handoff bool, summary string, resp *agentclient.RunResponse) (string, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		content = "متأسفانه نتوانستم پاسخی آماده کنم؛ همکار ما گفتگو را بررسی می‌کند."
		handoff = true
	}
	content = truncateRunes(content, 4000)
	if handoff && strings.TrimSpace(summary) == "" {
		summary = "گفتگو توسط عامل به همکار انسانی ارجاع شد."
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	idem := "agent_reply:" + runID
	if _, err := tx.Exec(ctx, `
		INSERT INTO messages(id,business_id,conversation_id,direction,sender,content,kind,idempotency_key,delivery_status)
		VALUES($1,$2,$3,'outbound','agent',$4,'text',$5,'pending')
		ON CONFLICT (business_id,idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`,
		uuid.NewString(), businessID, conversationID, content, idem); err != nil {
		return "", err
	}
	var msgID string
	if err := tx.QueryRow(ctx, `SELECT id FROM messages WHERE business_id=$1 AND idempotency_key=$2`, businessID, idem).Scan(&msgID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE agent_runs SET status='completed', provider=$3, model=$4, reply_message_id=$5, error='', finished_at=now()
		WHERE id=$1 AND business_id=$2`, runID, businessID, provider, model, msgID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE conversations SET
			last_message_at=now(),
			stage=CASE WHEN stage='new' THEN 'negotiating' ELSE stage END,
			status=CASE WHEN $3 THEN 'human' ELSE status END,
			summary=CASE WHEN $3 AND summary='' THEN $4 ELSE summary END
		WHERE id=$1 AND business_id=$2`, conversationID, businessID, handoff, summary); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	if resp != nil {
		if len(resp.Events) > 0 {
			// Persist any ordered trace events the agent did not already stream
			// live while the run was processing (e.g. the streaming call failed).
			// run_seq makes this idempotent: already-visible events are skipped
			// and the remaining tail is inserted in logical step order.
			lastAt := time.Time{}
			for i, ev := range resp.Events {
				if strings.TrimSpace(ev.Type) == "" {
					continue
				}
				at := s.now()
				if ev.At != nil && !ev.At.IsZero() {
					at = *ev.At
				}
				if !lastAt.IsZero() && at.Before(lastAt) {
					at = lastAt
				}
				lastAt = at
				payload := make(map[string]any, len(ev.Payload)+1)
				for k, v := range ev.Payload {
					payload[k] = v
				}
				if _, ok := payload["step"]; !ok {
					payload["step"] = ev.Step
				}
				s.logRunEventAt(ctx, businessID, conversationID, runID, ev.Type, ev.ToolName, payload, at, i)
			}
		} else {
			// Compatibility for an older agent response without an ordered trace.
			for _, d := range resp.Decisions {
				s.logEvent(ctx, businessID, conversationID, runID, "decision", "", map[string]any{"step": d.Step, "action": d.Action, "detail": d.Detail, "data": d.Data})
			}
			for _, v := range resp.GuardViolations {
				s.logEvent(ctx, businessID, conversationID, runID, "guard_violation", "", map[string]any{"rule": v.Rule, "detail": v.Detail})
			}
		}
	}
	s.logEvent(ctx, businessID, conversationID, runID, "agent_reply", "", map[string]any{
		"reply": content, "handoff": handoff, "provider": provider, "model": model, "message_id": msgID,
	})
	return msgID, nil
}

func (s *Server) processInboundMessage(ctx context.Context, job queue.Job) error {
	var content, kind, channelType, businessName string
	var metaRaw []byte
	var msgConvID, convStatus, msgDirection string
	err := s.pool.QueryRow(ctx, `
		SELECT m.content, m.kind, m.meta, m.conversation_id, c.status, m.direction, ch.type, b.name
		FROM messages m
		JOIN conversations c ON c.id=m.conversation_id AND c.business_id=m.business_id
		JOIN channels ch ON ch.id=c.channel_id AND ch.business_id=c.business_id
		JOIN businesses b ON b.id=m.business_id
		WHERE m.id=$1 AND m.business_id=$2`, job.MessageID, job.TenantID).Scan(&content, &kind, &metaRaw, &msgConvID, &convStatus, &msgDirection, &channelType, &businessName)
	if dbNotFound(err) {
		s.log.Warn("job references missing message", "message_id", job.MessageID)
		return nil
	}
	if err != nil {
		return err
	}
	if job.ConversationID != "" && msgConvID != job.ConversationID {
		return nil
	}
	if msgDirection != "inbound" {
		return nil
	}
	// A human may have taken over after the job was queued; in that case the
	// message is already in the inbox and the bot must stay silent.
	if convStatus != "bot" {
		return nil
	}
	runID, existingReply, skip, err := s.claimRun(ctx, job.TenantID, msgConvID, job.MessageID)
	if err != nil {
		return err
	}
	if skip {
		if existingReply != nil {
			if derr := s.deliverStoredMessage(ctx, job.TenantID, *existingReply); derr != nil {
				return derr
			}
		}
		return nil
	}

	// Voice notes: download from Telegram and transcribe through the agent service.
	if kind == "voice" {
		transcript, sttProvider, sttErr := s.transcribeVoice(ctx, job.TenantID, msgConvID, channelType, metaRaw)
		if sttErr != nil || strings.TrimSpace(transcript) == "" {
			if sttErr == nil {
				sttErr = errors.New("empty transcript")
			}
			s.logEvent(ctx, job.TenantID, msgConvID, runID, "stt_error", "", map[string]any{"error": sttErr.Error()})
			msgID, ferr := s.finalizeRun(ctx, runID, job.TenantID, msgConvID, voiceFallbackReply, "stt", "unavailable", true, "پیام صوتی قابل تبدیل خودکار نبود و برای بررسی انسانی ارجاع شد.", nil)
			if ferr != nil {
				return ferr
			}
			return s.deliverStoredMessage(ctx, job.TenantID, msgID)
		}
		transcript = strings.TrimSpace(transcript)
		if len([]rune(transcript)) > 4000 {
			transcript = string([]rune(transcript)[:4000])
		}
		metaPatch, _ := json.Marshal(map[string]any{"transcription": transcript, "stt_provider": sttProvider})
		if _, err := s.pool.Exec(ctx, `UPDATE messages SET content=$3, meta = meta || $4::jsonb WHERE id=$1 AND business_id=$2`, job.MessageID, job.TenantID, transcript, string(metaPatch)); err != nil {
			s.log.Warn("failed to store transcription", "error", err.Error())
		}
		s.logEvent(ctx, job.TenantID, msgConvID, runID, "stt_transcribed", "", map[string]any{"provider": sttProvider, "transcript": transcript})
		content = transcript
	}

	st, err := s.loadSettings(ctx, job.TenantID)
	if err != nil {
		return err
	}
	history, err := s.loadAgentHistory(ctx, job.TenantID, msgConvID, job.MessageID)
	if err != nil {
		return err
	}
	toolToken, err := auth.SignToolToken(s.cfg.ToolTokenSecret, auth.ToolClaims{Bid: job.TenantID, Cid: msgConvID, Rid: runID}, s.cfg.ToolTokenTTL, s.now())
	if err != nil {
		return err
	}
	req := agentclient.RunRequest{
		RunID: runID, TenantID: job.TenantID, ConversationID: msgConvID, MessageID: job.MessageID,
		Channel: channelType, Text: content, History: history, ToolToken: toolToken,
		Settings: agentclient.AgentSettings{
			BusinessName: businessName, Tone: st.Tone, DiscountCapPercent: st.DiscountCapPercent,
			WorkingHours: st.WorkingHours, DeliveryPolicy: st.DeliveryPolicy, Language: st.Language,
		},
	}
	resp, err := s.agent.Run(ctx, req)
	if err != nil {
		s.metrics.agentRuns.WithLabelValues("error").Inc()
		bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = s.pool.Exec(bg, `UPDATE agent_runs SET status='failed', error=$3, finished_at=now() WHERE id=$1 AND business_id=$2 AND status='processing'`, runID, job.TenantID, truncateRunes(err.Error(), 1000))
		s.logEvent(bg, job.TenantID, msgConvID, runID, "agent_error", "", map[string]any{"error": truncateRunes(err.Error(), 1000)})
		return err
	}
	msgID, err := s.finalizeRun(ctx, runID, job.TenantID, msgConvID, resp.Reply, resp.Provider, resp.Model, resp.Handoff, "", resp)
	if err != nil {
		return err
	}
	s.metrics.agentRuns.WithLabelValues("completed").Inc()
	return s.deliverStoredMessage(ctx, job.TenantID, msgID)
}

func (s *Server) loadAgentHistory(ctx context.Context, businessID, conversationID, beforeMessageID string) ([]agentclient.HistoryMessage, error) {
	var seq int64
	if err := s.pool.QueryRow(ctx, `SELECT seq FROM messages WHERE id=$1 AND business_id=$2`, beforeMessageID, businessID).Scan(&seq); err != nil {
		return nil, err
	}
	limit := s.cfg.MaxAgentHistory
	if limit < 1 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
		SELECT sender, content FROM messages
		WHERE conversation_id=$1 AND business_id=$2 AND seq < $3 AND content <> '' AND sender <> 'system'
		ORDER BY seq DESC LIMIT $4`, conversationID, businessID, seq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rev []agentclient.HistoryMessage
	for rows.Next() {
		var sender, text string
		if err := rows.Scan(&sender, &text); err != nil {
			return nil, err
		}
		role := "assistant"
		if sender == "customer" {
			role = "user"
		}
		rev = append(rev, agentclient.HistoryMessage{Role: role, Content: truncateRunes(text, 2000)})
	}
	out := make([]agentclient.HistoryMessage, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	return out, rows.Err()
}

func (s *Server) transcribeVoice(ctx context.Context, businessID, conversationID, channelType string, metaRaw []byte) (string, string, error) {
	if channelType != "telegram" {
		return "", "", errors.New("voice transcription is only supported for telegram")
	}
	var meta map[string]any
	_ = json.Unmarshal(metaRaw, &meta)
	fileID, _ := meta["voice_file_id"].(string)
	if fileID == "" {
		return "", "", errors.New("voice_file_id missing")
	}
	var encCreds string
	if err := s.pool.QueryRow(ctx, `
		SELECT ch.credentials FROM conversations c JOIN channels ch ON ch.id=c.channel_id AND ch.business_id=c.business_id
		WHERE c.id=$1 AND c.business_id=$2`, conversationID, businessID).Scan(&encCreds); err != nil {
		return "", "", err
	}
	plain, err := cryptoutil.Decrypt(s.cfg.CredentialsKey, encCreds)
	if err != nil {
		return "", "", err
	}
	token, err := channel.ParseTelegramCredentials(plain)
	if err != nil {
		return "", "", err
	}
	file, err := s.telegram.GetFile(ctx, token, fileID)
	if err != nil {
		return "", "", err
	}
	audio, err := s.telegram.DownloadFile(ctx, token, file.FilePath)
	if err != nil {
		return "", "", err
	}
	filename := filepath.Base(file.FilePath)
	if filename == "" || filename == "." || filename == "/" {
		filename = "voice.ogg"
	}
	res, err := s.agent.Transcribe(ctx, filename, audio)
	if err != nil {
		return "", "", err
	}
	return res.Text, res.Provider, nil
}

// handleDeadJob escalates to a human when the agent service exhausts retries,
// so a customer never sits in silence after an outage.
func (s *Server) handleDeadJob(ctx context.Context, job queue.Job, jobErr error) {
	if job.Type != queue.TypeProcessMessage {
		return
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	var convID, businessID, status string
	if err := s.pool.QueryRow(c, `SELECT conversation_id,business_id FROM messages WHERE id=$1 AND business_id=$2`, job.MessageID, job.TenantID).Scan(&convID, &businessID); err != nil {
		return
	}
	_ = s.pool.QueryRow(c, `SELECT status FROM conversations WHERE id=$1 AND business_id=$2`, convID, businessID).Scan(&status)
	if status == "closed" {
		return
	}
	var runID, runStatus string
	err := s.pool.QueryRow(c, `SELECT id,status FROM agent_runs WHERE inbound_message_id=$1 AND business_id=$2`, job.MessageID, businessID).Scan(&runID, &runStatus)
	if dbNotFound(err) {
		runID = uuid.NewString()
		if _, err := s.pool.Exec(c, `INSERT INTO agent_runs(id,business_id,conversation_id,inbound_message_id,status,error,finished_at) VALUES($1,$2,$3,$4,'failed',$5,now()) ON CONFLICT (inbound_message_id) DO NOTHING`,
			runID, businessID, convID, job.MessageID, truncateRunes(jobErr.Error(), 1000)); err != nil {
			return
		}
	} else if err != nil {
		return
	} else if runStatus == "completed" {
		return
	} else {
		_, _ = s.pool.Exec(c, `UPDATE agent_runs SET status='failed', error=$3, finished_at=now() WHERE id=$1 AND business_id=$2`, runID, businessID, truncateRunes(jobErr.Error(), 1000))
	}
	tx, err := s.pool.Begin(c)
	if err != nil {
		return
	}
	defer tx.Rollback(c)
	idem := "auto_handoff:" + runID
	if _, err := tx.Exec(c, `
		INSERT INTO messages(id,business_id,conversation_id,direction,sender,content,kind,idempotency_key,delivery_status)
		VALUES($1,$2,$3,'outbound','system',$4,'system',$5,'pending')
		ON CONFLICT (business_id,idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`,
		uuid.NewString(), businessID, convID, autoHandoffReply, idem); err != nil {
		return
	}
	if _, err := tx.Exec(c, `
		UPDATE conversations SET status='human', summary=CASE WHEN summary='' THEN $3 ELSE summary END, last_message_at=now()
		WHERE id=$1 AND business_id=$2`, convID, businessID, "پاسخ‌دهی خودکار ناموفق بود؛ گفتگو برای بررسی انسانی ارجاع شد."); err != nil {
		return
	}
	if err := tx.Commit(c); err != nil {
		return
	}
	var msgID string
	if err := s.pool.QueryRow(c, `SELECT id FROM messages WHERE business_id=$1 AND idempotency_key=$2`, businessID, idem).Scan(&msgID); err == nil {
		_ = s.deliverStoredMessage(c, businessID, msgID)
	}
	s.logEvent(c, businessID, convID, runID, "auto_handoff", "", map[string]any{"error": truncateRunes(jobErr.Error(), 500)})
	s.notifyOwner(c, businessID, "auto_handoff", "auto_handoff:"+runID, "پاسخ‌دهی خودکار ناموفق بود",
		fmt.Sprintf("مشتری: %s\nگفتگو برای بررسی انسانی ارجاع شد.\nخطا: %s", s.convContactName(c, businessID, convID), truncateRunes(jobErr.Error(), 300)),
		s.panelConvURL(convID))
	s.log.Info("agent job exhausted; conversation escalated", "conversation_id", convID, "job_id", job.ID)
}

// --- follow-up scheduler ----------------------------------------------------

func (s *Server) followUpLoop(ctx context.Context) {
	ticker := time.NewTicker(s.cfg.FollowUpInterval)
	defer ticker.Stop()
	initial := time.NewTimer(5 * time.Second)
	defer initial.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-initial.C:
			s.sweepAndLog(ctx)
		case <-ticker.C:
			s.sweepAndLog(ctx)
		}
	}
}

func (s *Server) sweepAndLog(ctx context.Context) {
	n, err := s.RunFollowUpSweep(ctx, s.now())
	if err != nil {
		s.log.Warn("follow-up sweep failed", "error", err.Error())
	} else if n > 0 {
		s.log.Info("follow-up sweep completed", "sent", n)
	}
}

func followUpTemplate(st agentSettingsDTO) string {
	var replies []cannedReply
	if json.Unmarshal(st.CannedReplies, &replies) == nil {
		for _, cr := range replies {
			if cr.Key == "follow_up" && strings.TrimSpace(cr.Text) != "" {
				return cr.Text
			}
		}
	}
	return defaultFollowUpMsg
}

// RunFollowUpSweep sends at most one nudge per eligible conversation per call,
// respecting working hours, per-conversation attempts, delay and the 24h cap.
func (s *Server) RunFollowUpSweep(ctx context.Context, now time.Time) (int, error) {
	rows, err := s.pool.Query(ctx, `SELECT business_id FROM agent_settings WHERE follow_up_enabled=true`)
	if err != nil {
		return 0, err
	}
	var tenants []string
	for rows.Next() {
		var bid string
		if err := rows.Scan(&bid); err == nil {
			tenants = append(tenants, bid)
		}
	}
	rows.Close()
	total := 0
	for _, bid := range tenants {
		ok, err := s.rdb.SetNX(ctx, "fy:followup:lock:"+bid, "1", 30*time.Second).Result()
		if err != nil || !ok {
			continue
		}
		n, err := s.runFollowUpForTenant(ctx, bid, now)
		_ = s.rdb.Del(ctx, "fy:followup:lock:"+bid).Err()
		if err != nil {
			s.log.Warn("follow-up tenant failed", "business_id", bid, "error", err.Error())
			continue
		}
		total += n
	}
	return total, nil
}

func (s *Server) runFollowUpForTenant(ctx context.Context, businessID string, now time.Time) (int, error) {
	st, err := s.loadSettings(ctx, businessID)
	if err != nil {
		return 0, err
	}
	if !st.FollowUpEnabled || st.FollowUpMaxAttempts <= 0 || st.FollowUpMaxPer24h <= 0 {
		return 0, nil
	}
	wh, err := ParseWorkingHours(st.WorkingHours)
	if err != nil {
		return 0, err
	}
	nowT := now.In(jalali.Tehran())
	today := time.Date(nowT.Year(), nowT.Month(), nowT.Day(), 0, 0, 0, 0, jalali.Tehran())
	open, closeT, ok, err := DayWindow(today, wh[DayKey(nowT.Weekday())])
	if err != nil {
		return 0, err
	}
	if !ok || nowT.Before(open) || !nowT.Before(closeT) {
		return 0, nil
	}
	cutoff := now.Add(-time.Duration(st.FollowUpDelayHours) * time.Hour)
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, COALESCE(ct.name,''), c.follow_up_attempts
		FROM conversations c
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		JOIN LATERAL (
			SELECT direction, created_at FROM messages m
			WHERE m.conversation_id=c.id AND m.business_id=c.business_id
			ORDER BY seq DESC LIMIT 1
		) lm ON true
		WHERE c.business_id=$1 AND c.status='bot' AND c.stage IN ('new','negotiating')
		  AND c.follow_up_attempts < $2 AND lm.direction='outbound'
		  AND lm.created_at <= $3 AND COALESCE(c.last_inbound_at, c.created_at) <= $3
		ORDER BY lm.created_at ASC LIMIT 100`, businessID, st.FollowUpMaxAttempts, cutoff)
	if err != nil {
		return 0, err
	}
	type candidate struct {
		id       string
		name     string
		attempts int
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.name, &c.attempts); err != nil {
			continue
		}
		candidates = append(candidates, c)
	}
	rows.Close()
	tpl := followUpTemplate(st)
	sent := 0
	for _, cand := range candidates {
		msg := tpl
		firstName := ""
		if f := strings.Fields(cand.name); len(f) > 0 {
			firstName = f[0]
		}
		if firstName == "" {
			firstName = "دوست عزیز"
		}
		msg = strings.ReplaceAll(msg, "{{name}}", firstName)
		ok, err := s.sendFollowUp(ctx, businessID, cand.id, msg, st, now, cutoff)
		if err != nil {
			s.log.Warn("follow-up send failed", "conversation_id", cand.id, "error", err.Error())
			continue
		}
		if ok {
			sent++
		}
	}
	return sent, nil
}

func (s *Server) sendFollowUp(ctx context.Context, businessID, conversationID, message string, st agentSettingsDTO, now, cutoff time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var attempts int
	if err := tx.QueryRow(ctx, `SELECT follow_up_attempts FROM conversations WHERE id=$1 AND business_id=$2 AND status='bot' FOR UPDATE`, conversationID, businessID).Scan(&attempts); err != nil {
		if dbNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if attempts >= st.FollowUpMaxAttempts {
		return false, nil
	}
	var direction string
	var lastAt time.Time
	if err := tx.QueryRow(ctx, `SELECT direction,created_at FROM messages WHERE conversation_id=$1 AND business_id=$2 ORDER BY seq DESC LIMIT 1`, conversationID, businessID).Scan(&direction, &lastAt); err != nil {
		if dbNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if direction != "outbound" || lastAt.After(cutoff) {
		return false, nil
	}
	var last24 int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM follow_ups WHERE business_id=$1 AND conversation_id=$2 AND sent_at > $3`, businessID, conversationID, now.Add(-24*time.Hour)).Scan(&last24); err != nil {
		return false, err
	}
	if last24 >= st.FollowUpMaxPer24h {
		return false, nil
	}
	var lastInbound time.Time
	if err := tx.QueryRow(ctx, `SELECT COALESCE(last_inbound_at, created_at) FROM conversations WHERE id=$1 AND business_id=$2`, conversationID, businessID).Scan(&lastInbound); err != nil {
		return false, err
	}
	idem := fmt.Sprintf("follow_up:%s:%d:%d", conversationID, attempts+1, lastInbound.Unix())
	msgID := uuid.NewString()
	err = tx.QueryRow(ctx, `
		INSERT INTO messages(id,business_id,conversation_id,direction,sender,content,kind,idempotency_key,delivery_status)
		VALUES($1,$2,$3,'outbound','agent',$4,'text',$5,'pending')
		ON CONFLICT (business_id,idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING RETURNING id`,
		msgID, businessID, conversationID, message, idem).Scan(&msgID)
	if dbNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE conversations SET follow_up_attempts=follow_up_attempts+1, last_follow_up_at=$3, last_message_at=$3
		WHERE id=$1 AND business_id=$2`, conversationID, businessID, now); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO follow_ups(id,business_id,conversation_id,message,sent_at) VALUES($1,$2,$3,$4,$5)`, uuid.NewString(), businessID, conversationID, message, now); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	s.logEvent(ctx, businessID, conversationID, "", "follow_up", "", map[string]any{"attempt": attempts + 1, "message_id": msgID, "message": message})
	if err := s.q.Enqueue(ctx, queue.Job{ID: uuid.NewString(), Type: queue.TypeDeliverMessage, TenantID: businessID, ConversationID: conversationID, MessageID: msgID}); err != nil {
		s.log.Warn("follow-up stored but delivery enqueue failed", "error", err.Error(), "message_id", msgID)
	}
	return true, nil
}

var _ = pgx.ErrNoRows
