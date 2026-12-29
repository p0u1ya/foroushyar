package queue

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func testQueue(t *testing.T, maxAttempts int, base time.Duration) (*RedisQueue, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	q := NewRedis(rdb, Options{
		MaxAttempts:  maxAttempts,
		BaseBackoff:  base,
		BlockTimeout: 50 * time.Millisecond,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return q, mr
}

func TestBackoff(t *testing.T) {
	base := 2 * time.Second
	if got := Backoff(1, base); got != 2*time.Second {
		t.Fatalf("attempt 1: %v", got)
	}
	if got := Backoff(3, base); got != 8*time.Second {
		t.Fatalf("attempt 3: %v", got)
	}
	if got := Backoff(20, base); got != 5*time.Minute {
		t.Fatalf("cap: %v", got)
	}
}

func TestEnqueueConsumeAndIdempotentRetry(t *testing.T) {
	q, _ := testQueue(t, 3, 20*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := q.Enqueue(ctx, Job{ID: "j1", Type: TypeProcessMessage, TenantID: "t1", MessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	var calls int32
	done := make(chan struct{})
	go func() {
		_ = q.Consume(ctx, "c1", func(ctx context.Context, job Job) error {
			if atomic.AddInt32(&calls, 1) == 1 {
				return errors.New("transient")
			}
			close(done)
			return nil
		}, nil)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("job was not retried and completed in time")
	}
	if got := atomic.LoadInt32(&calls); got < 2 {
		t.Fatalf("expected retry, calls=%d", got)
	}
}

func TestDeadLetterAfterMaxAttempts(t *testing.T) {
	q, _ := testQueue(t, 2, 10*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := q.Enqueue(ctx, Job{ID: "j2", Type: TypeDeliverMessage}); err != nil {
		t.Fatal(err)
	}
	dead := make(chan Job, 1)
	go func() {
		_ = q.Consume(ctx, "c1", func(ctx context.Context, job Job) error {
			return errors.New("permanent")
		}, func(ctx context.Context, job Job, err error) {
			dead <- job
		})
	}()
	select {
	case job := <-dead:
		if job.Attempt != 2 {
			t.Fatalf("dead job attempts=%d", job.Attempt)
		}
		if n, _ := q.client.XLen(context.Background(), q.opt.DeadStream).Result(); n != 1 {
			t.Fatalf("dead stream len=%d", n)
		}
	case <-ctx.Done():
		t.Fatal("dead letter handler not called")
	}
}
