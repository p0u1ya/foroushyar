// Package queue implements a Redis Streams job queue with consumer groups,
// retries with exponential backoff, a delayed set, a dead-letter stream and
// idle-message reclaim. Handlers are expected to be idempotent: the queue
// prefers at-least-once delivery over silent loss.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	TypeProcessMessage = "agent.process_message"
	TypeDeliverMessage = "deliver_message"
)

type Job struct {
	ID             string    `json:"id"`
	Type           string    `json:"type"`
	TenantID       string    `json:"tenant_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	MessageID      string    `json:"message_id,omitempty"`
	Attempt        int       `json:"attempt"`
	CreatedAt      time.Time `json:"created_at"`
	LastError      string    `json:"last_error,omitempty"`
}

type Handler func(ctx context.Context, job Job) error
type DeadHandler func(ctx context.Context, job Job, err error)

type Options struct {
	Stream       string
	Group        string
	DelayedKey   string
	DeadStream   string
	MaxAttempts  int
	BaseBackoff  time.Duration
	BlockTimeout time.Duration
	Logger       *slog.Logger
}

type RedisQueue struct {
	client  *redis.Client
	opt     Options
	log     *slog.Logger
	handler Handler
	onDead  DeadHandler
}

func NewRedis(client *redis.Client, opt Options) *RedisQueue {
	if opt.Stream == "" {
		opt.Stream = "fy:jobs:stream"
	}
	if opt.Group == "" {
		opt.Group = "fy-workers"
	}
	if opt.DelayedKey == "" {
		opt.DelayedKey = "fy:jobs:delayed"
	}
	if opt.DeadStream == "" {
		opt.DeadStream = "fy:jobs:dead"
	}
	if opt.MaxAttempts <= 0 {
		opt.MaxAttempts = 4
	}
	if opt.BaseBackoff <= 0 {
		opt.BaseBackoff = 2 * time.Second
	}
	if opt.BlockTimeout <= 0 {
		opt.BlockTimeout = 2 * time.Second
	}
	l := opt.Logger
	if l == nil {
		l = slog.Default()
	}
	return &RedisQueue{client: client, opt: opt, log: l}
}

// Backoff returns the delay before the next attempt after `attempt` failures.
func Backoff(attempt int, base time.Duration) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if base <= 0 {
		base = time.Second
	}
	d := base
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= 5*time.Minute {
			return 5 * time.Minute
		}
	}
	if d > 5*time.Minute {
		return 5 * time.Minute
	}
	return d
}

func (q *RedisQueue) EnsureGroup(ctx context.Context) error {
	err := q.client.XGroupCreateMkStream(ctx, q.opt.Stream, q.opt.Group, "0").Err()
	if err != nil && !isBusyGroup(err) {
		return fmt.Errorf("create consumer group: %w", err)
	}
	return nil
}

func isBusyGroup(err error) bool {
	return err != nil && len(err.Error()) >= 9 && err.Error()[:9] == "BUSYGROUP"
}

func (q *RedisQueue) Enqueue(ctx context.Context, job Job) error {
	if job.ID == "" {
		return errors.New("job id is required")
	}
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	return q.client.XAdd(ctx, &redis.XAddArgs{Stream: q.opt.Stream, Values: map[string]any{"job": string(raw)}}).Err()
}

// Consume runs until ctx is cancelled. It is safe to run several consumers in
// parallel (each with a distinct consumer name).
func (q *RedisQueue) Consume(ctx context.Context, consumer string, handler Handler, onDead DeadHandler) error {
	if err := q.EnsureGroup(ctx); err != nil {
		return err
	}
	q.handler = handler
	q.onDead = onDead
	lastReclaim := time.Time{}
	lastPromote := time.Time{}
	for {
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(lastPromote) > 200*time.Millisecond {
			q.promoteDue(ctx)
			lastPromote = time.Now()
		}
		if time.Since(lastReclaim) > 30*time.Second {
			q.reclaimIdle(ctx, consumer)
			lastReclaim = time.Now()
		}
		res, err := q.client.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    q.opt.Group,
			Consumer: consumer,
			Streams:  []string{q.opt.Stream, ">"},
			Count:    8,
			Block:    q.opt.BlockTimeout,
		}).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				continue
			}
			if ctx.Err() != nil {
				return nil
			}
			q.log.Warn("queue read failed", "error", err.Error())
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
			}
			continue
		}
		for _, stream := range res {
			q.handleMessages(ctx, stream.Messages)
		}
	}
}

func (q *RedisQueue) promoteDue(ctx context.Context) {
	now := fmt.Sprintf("%d", time.Now().UnixMilli())
	items, err := q.client.ZRangeByScore(ctx, q.opt.DelayedKey, &redis.ZRangeBy{Min: "-inf", Max: now, Count: 50}).Result()
	if err != nil || len(items) == 0 {
		return
	}
	for _, raw := range items {
		if err := q.client.XAdd(ctx, &redis.XAddArgs{Stream: q.opt.Stream, Values: map[string]any{"job": raw}}).Err(); err != nil {
			q.log.Warn("promote delayed job failed", "error", err.Error())
			continue
		}
		_ = q.client.ZRem(ctx, q.opt.DelayedKey, raw).Err()
	}
}

func (q *RedisQueue) reclaimIdle(ctx context.Context, consumer string) {
	start := "0-0"
	for i := 0; i < 5; i++ {
		msgs, next, err := q.client.XAutoClaim(ctx, &redis.XAutoClaimArgs{
			Stream: q.opt.Stream, Group: q.opt.Group, Consumer: consumer, MinIdle: 90 * time.Second, Start: start, Count: 16,
		}).Result()
		if err != nil {
			return
		}
		if len(msgs) > 0 {
			q.log.Info("reclaimed idle jobs", "count", len(msgs))
			q.handleMessages(ctx, msgs)
		}
		if next == "0-0" || next == "" {
			return
		}
		start = next
	}
}

func (q *RedisQueue) handleMessages(ctx context.Context, msgs []redis.XMessage) {
	for _, m := range msgs {
		if ctx.Err() != nil {
			return
		}
		raw, _ := m.Values["job"].(string)
		var job Job
		if err := json.Unmarshal([]byte(raw), &job); err != nil {
			q.log.Error("malformed job moved to dead letter", "id", m.ID, "error", err.Error())
			_ = q.client.XAdd(ctx, &redis.XAddArgs{Stream: q.opt.DeadStream, Values: map[string]any{"raw": raw, "error": "malformed job"}}).Err()
			_ = q.client.XAck(ctx, q.opt.Stream, q.opt.Group, m.ID).Err()
			continue
		}
		err := q.handler(ctx, job)
		if err == nil {
			_ = q.client.XAck(ctx, q.opt.Stream, q.opt.Group, m.ID).Err()
			continue
		}
		if ctx.Err() != nil {
			// Shutdown in progress: leave the message pending so it can be reclaimed.
			return
		}
		job.Attempt++
		job.LastError = err.Error()
		if job.Attempt >= q.opt.MaxAttempts {
			deadRaw, _ := json.Marshal(job)
			_ = q.client.XAdd(ctx, &redis.XAddArgs{Stream: q.opt.DeadStream, Values: map[string]any{"job": string(deadRaw), "error": err.Error()}}).Err()
			if q.onDead != nil {
				q.onDead(ctx, job, err)
			}
			_ = q.client.XAck(ctx, q.opt.Stream, q.opt.Group, m.ID).Err()
			q.log.Error("job exhausted retries", "job_id", job.ID, "type", job.Type, "attempts", job.Attempt, "error", err.Error())
			continue
		}
		rawBytes, _ := json.Marshal(job)
		delay := Backoff(job.Attempt, q.opt.BaseBackoff)
		score := float64(time.Now().Add(delay).UnixMilli())
		if zerr := q.client.ZAdd(ctx, q.opt.DelayedKey, redis.Z{Score: score, Member: string(rawBytes)}).Err(); zerr != nil {
			q.log.Error("schedule retry failed; leaving message pending", "error", zerr.Error())
			continue
		}
		_ = q.client.XAck(ctx, q.opt.Stream, q.opt.Group, m.ID).Err()
		q.log.Warn("job failed; scheduled retry", "job_id", job.ID, "type", job.Type, "attempt", job.Attempt, "delay", delay.String(), "error", err.Error())
	}
}
