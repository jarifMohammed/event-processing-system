package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"event-processing-system/internal/model"

	"github.com/google/uuid"
	"github.com/segmentio/kafka-go"
)

// EventPublisher decouples HTTP handling from Kafka so handlers can be unit-tested.
type EventPublisher interface {
	Publish(ctx context.Context, key string, value []byte) error
}

type kafkaPublisher struct {
	writer *kafka.Writer
}

func (k *kafkaPublisher) Publish(ctx context.Context, key string, value []byte) error {
	return k.writer.WriteMessages(ctx, kafka.Message{
		Key:   []byte(key),
		Value: value,
	})
}

func newOrdersHandler(pub EventPublisher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			slog.Warn("method not allowed", "method", r.Method)
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

		var body struct {
			UserID string  `json:"user_id"`
			Amount float64 `json:"amount"`
		}

		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			slog.Error("invalid json request", "error", err)
			http.Error(w, "Invalid JSON", http.StatusBadRequest)
			return
		}

		if strings.TrimSpace(body.UserID) == "" || body.Amount <= 0 {
			slog.Warn("invalid input data", "user_id", body.UserID, "amount", body.Amount)
			http.Error(w, "Invalid input", http.StatusBadRequest)
			return
		}

		idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if len(idempotencyKey) > 128 {
			http.Error(w, "Idempotency-Key too long", http.StatusBadRequest)
			return
		}
		if idempotencyKey == "" {
			idempotencyKey = uuid.New().String()
		}

		event := model.OrderEvent{
			EventID:   idempotencyKey,
			UserID:    body.UserID,
			Amount:    body.Amount,
			CreatedAt: time.Now().UTC(),
		}

		data, err := json.Marshal(event)
		if err != nil {
			slog.Error("failed to serialize event", "event_id", event.EventID, "error", err)
			http.Error(w, "Failed to serialize event", http.StatusInternalServerError)
			return
		}

		if err := pub.Publish(r.Context(), event.EventID, data); err != nil {
			slog.Error("failed to publish event to kafka", "event_id", event.EventID, "error", err)
			http.Error(w, "Failed to publish event", http.StatusInternalServerError)
			return
		}

		slog.Info("event published", "event_id", event.EventID, "user_id", event.UserID)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status":   "success",
			"event_id": event.EventID,
		})
	}
}

func newMux(pub EventPublisher) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/orders", newOrdersHandler(pub))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	return mux
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	brokers := strings.Split(getenv("KAFKA_BROKERS", "localhost:9092"), ",")
	topic := getenv("KAFKA_TOPIC", "orders.created")
	addr := getenv("PRODUCER_ADDR", ":8081")

	writer := kafka.NewWriter(kafka.WriterConfig{
		Brokers: brokers,
		Topic:   topic,
	})
	defer writer.Close()

	server := &http.Server{
		Addr:         addr,
		Handler:      newMux(&kafkaPublisher{writer: writer}),
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		slog.Info("Producer API running", "addr", addr, "topic", topic)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server failed", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	slog.Info("shutting down producer...")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		slog.Error("forced shutdown", "error", err)
	}
	slog.Info("producer exited cleanly")
}
