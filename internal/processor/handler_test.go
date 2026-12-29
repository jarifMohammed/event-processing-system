package processor

import (
	"context"
	"errors"
	"testing"

	"event-processing-system/internal/model"

	"github.com/segmentio/kafka-go"
)

type fakeDLQ struct {
	calls int
	msgs  []kafka.Message
	err   error
}

func (d *fakeDLQ) Publish(_ context.Context, msg kafka.Message, _ error) error {
	d.calls++
	d.msgs = append(d.msgs, msg)
	return d.err
}

type fakeCommitter struct {
	calls int
	msgs  []kafka.Message
	err   error
}

func (c *fakeCommitter) CommitMessages(_ context.Context, msgs ...kafka.Message) error {
	c.calls++
	c.msgs = append(c.msgs, msgs...)
	return c.err
}

func TestHandleMessageCommitsOnSuccess(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	p := &Processor{Store: store, MaxRetries: 1}
	dlq := &fakeDLQ{}
	committer := &fakeCommitter{}

	msg := kafka.Message{
		Topic:     "orders.created",
		Partition: 0,
		Offset:    12,
		Value:     mustMarshal(t, model.OrderEvent{EventID: "e10", UserID: "u1", Amount: 20}),
	}

	if err := p.HandleMessage(context.Background(), msg, dlq, committer); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dlq.calls != 0 {
		t.Fatalf("expected no DLQ publish, got %d", dlq.calls)
	}
	if committer.calls != 1 || committer.msgs[0].Offset != 12 {
		t.Fatalf("expected offset 12 committed, got calls=%d", committer.calls)
	}
}

func TestHandleMessageRoutesToDLQAndCommitsAfterDLQWrite(t *testing.T) {
	t.Parallel()

	store := &fakeStore{errs: []error{errors.New("db dead")}}
	p := &Processor{Store: store, MaxRetries: 1}
	dlq := &fakeDLQ{}
	committer := &fakeCommitter{}

	msg := kafka.Message{
		Topic:  "orders.created",
		Offset: 99,
		Value:  mustMarshal(t, model.OrderEvent{EventID: "e11", UserID: "u1", Amount: 50}),
	}

	if err := p.HandleMessage(context.Background(), msg, dlq, committer); err != nil {
		t.Fatalf("expected nil after DLQ handoff and commit, got %v", err)
	}
	if dlq.calls != 1 {
		t.Fatalf("expected 1 DLQ publish, got %d", dlq.calls)
	}
	if committer.calls != 1 || committer.msgs[0].Offset != 99 {
		t.Fatalf("expected offset 99 committed after DLQ write, got calls=%d", committer.calls)
	}
}

func TestHandleMessageLeavesOffsetUncommittedWhenDLQFails(t *testing.T) {
	t.Parallel()

	dlqBoom := errors.New("dlq broker down")
	store := &fakeStore{errs: []error{errors.New("db dead")}}
	p := &Processor{Store: store, MaxRetries: 1}
	dlq := &fakeDLQ{err: dlqBoom}
	committer := &fakeCommitter{}

	msg := kafka.Message{
		Topic:  "orders.created",
		Offset: 100,
		Value:  mustMarshal(t, model.OrderEvent{EventID: "e12", UserID: "u1", Amount: 50}),
	}

	err := p.HandleMessage(context.Background(), msg, dlq, committer)
	if !errors.Is(err, dlqBoom) {
		t.Fatalf("expected DLQ error, got %v", err)
	}
	if committer.calls != 0 {
		t.Fatalf("offset must NOT be committed when DLQ write fails, got %d", committer.calls)
	}
}
