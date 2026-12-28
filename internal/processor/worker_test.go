package processor

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"event-processing-system/internal/model"
)

type fakeStore struct {
	mu     sync.Mutex
	calls  int
	errs   []error
	events []model.OrderEvent
}

func (f *fakeStore) Insert(_ context.Context, event model.OrderEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.events = append(f.events, event)
	if f.calls <= len(f.errs) {
		return f.errs[f.calls-1]
	}
	return nil
}

func mustMarshal(t *testing.T, event model.OrderEvent) []byte {
	t.Helper()
	b, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	return b
}

func TestProcessWithRetrySuccessOnFirstAttempt(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	p := &Processor{Store: store, BaseBackoff: time.Second}

	payload := mustMarshal(t, model.OrderEvent{EventID: "e1", UserID: "u1", Amount: 100})
	if err := p.ProcessWithRetry(context.Background(), payload); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.calls != 1 {
		t.Fatalf("expected 1 call, got %d", store.calls)
	}
}

func TestProcessWithRetryInvalidJSONSkipsStore(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	p := &Processor{Store: store}

	if err := p.ProcessWithRetry(context.Background(), []byte(`{invalid`)); err == nil {
		t.Fatal("expected unmarshal error, got nil")
	}
	if store.calls != 0 {
		t.Fatalf("expected 0 store calls, got %d", store.calls)
	}
}

func TestProcessWithRetryExponentialBackoffThenSuccess(t *testing.T) {
	t.Parallel()

	var sleeps []time.Duration
	store := &fakeStore{
		errs: []error{errors.New("db busy"), errors.New("timeout")},
	}
	p := &Processor{
		Store:       store,
		MaxRetries:  3,
		BaseBackoff: time.Second,
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
	}

	payload := mustMarshal(t, model.OrderEvent{EventID: "e2", UserID: "u2", Amount: 25.5})
	if err := p.ProcessWithRetry(context.Background(), payload); err != nil {
		t.Fatalf("expected success on 3rd attempt, got %v", err)
	}
	if store.calls != 3 {
		t.Fatalf("expected 3 calls, got %d", store.calls)
	}
	if len(sleeps) != 2 || sleeps[0] != time.Second || sleeps[1] != 2*time.Second {
		t.Fatalf("unexpected backoff sequence: %v", sleeps)
	}
}

func TestProcessWithRetryExhaustsRetries(t *testing.T) {
	t.Parallel()

	boom := errors.New("permanent failure")
	var sleeps []time.Duration
	store := &fakeStore{errs: []error{boom, boom, boom}}
	p := &Processor{
		Store:       store,
		MaxRetries:  3,
		BaseBackoff: 500 * time.Millisecond,
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
	}

	payload := mustMarshal(t, model.OrderEvent{EventID: "e3", UserID: "u3", Amount: 5})
	err := p.ProcessWithRetry(context.Background(), payload)
	if !errors.Is(err, boom) {
		t.Fatalf("expected permanent failure, got %v", err)
	}
	if store.calls != 3 {
		t.Fatalf("expected 3 attempts, got %d", store.calls)
	}
	// No unnecessary trailing sleep after final failed attempt.
	if len(sleeps) != 2 || sleeps[0] != 500*time.Millisecond || sleeps[1] != time.Second {
		t.Fatalf("unexpected sleeps: %v", sleeps)
	}
}

func TestProcessWithRetryStopsOnContextCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	store := &fakeStore{errs: []error{errors.New("transient")}}
	p := &Processor{
		Store:       store,
		MaxRetries:  3,
		BaseBackoff: time.Second,
		Sleep: func(ctx context.Context, _ time.Duration) error {
			cancel()
			return ctx.Err()
		},
	}

	payload := mustMarshal(t, model.OrderEvent{EventID: "e4", UserID: "u4", Amount: 9})
	if err := p.ProcessWithRetry(ctx, payload); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if store.calls != 1 {
		t.Fatalf("expected 1 call before cancel, got %d", store.calls)
	}
}

func TestWorkerDrainsChannel(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	jobs := make(chan []byte, 2)
	jobs <- mustMarshal(t, model.OrderEvent{EventID: "e5", UserID: "u5", Amount: 1})
	jobs <- mustMarshal(t, model.OrderEvent{EventID: "e6", UserID: "u6", Amount: 2})
	close(jobs)

	Worker(context.Background(), store, jobs, 0)

	if store.calls != 2 {
		t.Fatalf("expected 2 processed events, got %d", store.calls)
	}
}
