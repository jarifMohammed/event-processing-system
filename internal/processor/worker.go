package processor

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"event-processing-system/internal/model"
)

const (
	defaultMaxRetries  = 3
	defaultBaseBackoff = time.Second
)

// EventStore persists processed order events idempotently.
type EventStore interface {
	Insert(ctx context.Context, event model.OrderEvent) error
}

// SleepFunc waits for d or returns early if ctx is cancelled.
type SleepFunc func(ctx context.Context, d time.Duration) error

// Processor consumes serialized OrderEvent payloads with bounded retries
// and exponential backoff.
type Processor struct {
	Store       EventStore
	MaxRetries  int
	BaseBackoff time.Duration
	Sleep       SleepFunc
}

func (p *Processor) maxRetries() int {
	if p.MaxRetries > 0 {
		return p.MaxRetries
	}
	return defaultMaxRetries
}

func (p *Processor) baseBackoff() time.Duration {
	if p.BaseBackoff > 0 {
		return p.BaseBackoff
	}
	return defaultBaseBackoff
}

func (p *Processor) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Worker drains jobs until the channel closes or ctx is cancelled.
func (p *Processor) Worker(ctx context.Context, jobs <-chan []byte, id int) {
	for job := range jobs {
		slog.Info("worker processing event", "worker_id", id)
		_ = p.ProcessWithRetry(ctx, job)
	}
}

// ProcessWithRetry decodes and persists a single event with exponential backoff
// (base, 2*base, 4*base, ...).
func (p *Processor) ProcessWithRetry(ctx context.Context, data []byte) error {
	var event model.OrderEvent
	if err := json.Unmarshal(data, &event); err != nil {
		slog.Error("failed to unmarshal event", "error", err)
		return err
	}

	maxRetries := p.maxRetries()
	base := p.baseBackoff()
	var lastErr error

	for attempt := 0; attempt < maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			slog.Warn("aborting event processing due to context cancellation", "event_id", event.EventID, "error", err)
			return err
		}

		lastErr = p.Store.Insert(ctx, event)
		if lastErr == nil {
			slog.Info("event processed successfully", "event_id", event.EventID, "user_id", event.UserID)
			return nil
		}

		backoff := base << attempt
		slog.Warn("retry processing event",
			"retry_count", attempt+1,
			"event_id", event.EventID,
			"backoff_seconds", backoff.Seconds(),
			"error", lastErr,
		)

		if attempt < maxRetries-1 {
			if err := p.sleep(ctx, backoff); err != nil {
				return err
			}
		}
	}

	slog.Error("failed to process event after max retries", "event_id", event.EventID, "error", lastErr)
	return lastErr
}

// Worker starts a worker using default retry settings.
func Worker(ctx context.Context, store EventStore, jobs <-chan []byte, id int) {
	(&Processor{Store: store}).Worker(ctx, jobs, id)
}
