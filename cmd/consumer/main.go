package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"

	"event-processing-system/internal/processor"
	"event-processing-system/internal/repository"
)

type kafkaDLQPublisher struct {
	writer *kafka.Writer
}

func (d *kafkaDLQPublisher) Publish(ctx context.Context, msg kafka.Message, cause error) error {
	headers := append([]kafka.Header{}, msg.Headers...)
	headers = append(headers,
		kafka.Header{Key: "x-error", Value: []byte(cause.Error())},
		kafka.Header{Key: "x-original-topic", Value: []byte(msg.Topic)},
	)
	return d.writer.WriteMessages(ctx, kafka.Message{
		Key:     msg.Key,
		Value:   msg.Value,
		Headers: headers,
	})
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getenvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	dbURL := getenv("DATABASE_URL", "postgres://postgres:pass@localhost:5433/events")
	brokers := strings.Split(getenv("KAFKA_BROKERS", "localhost:9092"), ",")
	topic := getenv("KAFKA_TOPIC", "orders.created")
	dlqTopic := getenv("KAFKA_DLQ_TOPIC", topic+".dlq")
	groupID := getenv("KAFKA_GROUP_ID", "order-processor-group")
	workerCount := getenvInt("WORKER_COUNT", 5)

	dbpool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		slog.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer dbpool.Close()

	repo := &repository.EventRepository{DB: dbpool}
	proc := &processor.Processor{
		Store:       repo,
		MaxRetries:  3,
		BaseBackoff: time.Second,
	}

	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        brokers,
		Topic:          topic,
		GroupID:        groupID,
		CommitInterval: 0, // manual commit after DB persistence or DLQ handoff
	})
	defer reader.Close()

	dlqWriter := kafka.NewWriter(kafka.WriterConfig{
		Brokers: brokers,
		Topic:   dlqTopic,
	})
	defer dlqWriter.Close()
	dlq := &kafkaDLQPublisher{writer: dlqWriter}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	jobs := make(chan kafka.Message, 100)
	var wg sync.WaitGroup

	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for msg := range jobs {
				slog.Info("worker processing event", "worker_id", workerID, "offset", msg.Offset)
				_ = proc.HandleMessage(ctx, msg, dlq, reader)
			}
		}(i)
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-quit
		slog.Info("shutting down consumer...")
		cancel()
	}()

	slog.Info("Consumer service started",
		"topic", topic, "dlq_topic", dlqTopic, "group", groupID, "workers", workerCount)

consume:
	for {
		// FetchMessage leaves the offset uncommitted until HandleMessage finishes.
		msg, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			slog.Error("kafka fetch error", "error", err)
			continue
		}
		select {
		case jobs <- msg:
		case <-ctx.Done():
			break consume
		}
	}

	close(jobs)
	wg.Wait()
	slog.Info("consumer stopped gracefully")
}
