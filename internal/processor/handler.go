package processor

import (
	"context"
	"log/slog"

	"github.com/segmentio/kafka-go"
)

// DLQPublisher routes unrecoverable messages to a dead-letter topic.
type DLQPublisher interface {
	Publish(ctx context.Context, msg kafka.Message, cause error) error
}

// MessageCommitter acknowledges a Kafka offset only after processing or DLQ handoff.
type MessageCommitter interface {
	CommitMessages(ctx context.Context, msgs ...kafka.Message) error
}

// HandleMessage processes one Kafka message with explicit offset acknowledgement:
//   - On success: commits the offset.
//   - On terminal failure: publishes to DLQ and commits only if DLQ write succeeds.
//   - If DLQ write fails (or DLQ is unset): leaves the offset uncommitted for redelivery.
func (p *Processor) HandleMessage(
	ctx context.Context,
	msg kafka.Message,
	dlq DLQPublisher,
	committer MessageCommitter,
) error {
	procErr := p.ProcessWithRetry(ctx, msg.Value)
	if procErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if dlq == nil {
			slog.Error("event failed and no DLQ configured; offset left uncommitted",
				"topic", msg.Topic, "partition", msg.Partition, "offset", msg.Offset, "error", procErr)
			return procErr
		}
		if dlqErr := dlq.Publish(ctx, msg, procErr); dlqErr != nil {
			slog.Error("failed to publish event to DLQ; offset left uncommitted",
				"topic", msg.Topic, "partition", msg.Partition, "offset", msg.Offset, "error", dlqErr)
			return dlqErr
		}
		slog.Warn("event routed to DLQ after max retries",
			"topic", msg.Topic, "partition", msg.Partition, "offset", msg.Offset)
	}

	if err := committer.CommitMessages(ctx, msg); err != nil {
		slog.Error("failed to commit kafka offset",
			"topic", msg.Topic, "partition", msg.Partition, "offset", msg.Offset, "error", err)
		return err
	}

	return nil
}
