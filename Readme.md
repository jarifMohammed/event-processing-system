# Event Processing System

[![CI](https://github.com/jarifMohammed/event-processing-system/actions/workflows/ci.yml/badge.svg)](https://github.com/jarifMohammed/event-processing-system/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](./LICENSE)

Kafka-based event-driven processing system built with Go and PostgreSQL. Designed to demonstrate resilient **distributed systems patterns**: bounded worker pools, context-aware exponential backoff, idempotent database persistence, structured JSON logging, and graceful shutdown draining.

---

## Architecture

```text
Client
  ↓ POST /orders
Producer API (Go net/http + slog JSON + request body limits)
  ↓ Kafka topic: orders.created (key = event_id)
Consumer Group (bounded channel + worker pool + WaitGroup drain)
  ↓ Exponential backoff (1s, 2s, 4s) + ctx cancellation
PostgreSQL (idempotent insert on UNIQUE event_id)
```

---

## System Design Patterns

- **Event-Driven Architecture (EDA)**: Decouples order ingestion from downstream persistence via Kafka.
- **Backpressure & Bounded Concurrency**: Fixed worker pool reading from a buffered channel; `close(jobs)` + `sync.WaitGroup` drains in-flight work on `SIGINT`/`SIGTERM`.
- **Idempotent Storage (At-Least-Once → Effectively-Once)**: Checks PostgreSQL error code `23505` via `errors.As(*pgconn.PgError)` instead of brittle string matching.
- **Resilient Retries**: Context-aware exponential backoff (`base << attempt`) with injected `SleepFunc` for deterministic unit tests.
- **Observability**: Structured JSON logs (`log/slog`) with `event_id`, `user_id`, retry count, and backoff metadata.

---

## Tech Stack

- **Language**: Go 1.25
- **Broker**: Apache Kafka (`segmentio/kafka-go`)
- **Database**: PostgreSQL (`jackc/pgx/v5`)
- **Infrastructure**: Docker & Docker Compose
- **CI**: GitHub Actions (`gofmt`, `go vet`, `go test -race`, coverage, `go build`)

---

## Configuration

| Variable | Default | Service |
| --- | --- | --- |
| `KAFKA_BROKERS` | `localhost:9092` | Producer & Consumer |
| `KAFKA_TOPIC` | `orders.created` | Producer & Consumer |
| `PRODUCER_ADDR` | `:8081` | Producer |
| `KAFKA_GROUP_ID` | `order-processor-group` | Consumer |
| `DATABASE_URL` | `postgres://postgres:pass@localhost:5433/events` | Consumer |
| `WORKER_COUNT` | `5` | Consumer |

---

## Setup

### 1. Start Infrastructure

```bash
docker compose up -d
```

### 2. Create Kafka Topic

```bash
docker exec -it kafka kafka-topics \
  --create \
  --topic orders.created \
  --bootstrap-server localhost:9092 \
  --partitions 1 \
  --replication-factor 1
```

### 3. Create PostgreSQL Schema

```sql
CREATE TABLE IF NOT EXISTS processed_events (
  event_id   TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL,
  amount     DOUBLE PRECISION NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

### 4. Run Producer & Consumer

```bash
go run ./cmd/producer
go run ./cmd/consumer
```

---

## Testing & CI

```bash
gofmt -l .
go vet ./...
go test -race -cover ./...
go build ./...
```

---

## Demo & Walkthrough

> **Walkthrough Video:** _Add your 60-second Loom / YouTube walkthrough URL here once recorded._

```bash
# Health check
curl http://localhost:8081/healthz

# Publish an order event
curl -X POST http://localhost:8081/orders \
  -H "Content-Type: application/json" \
  -d '{"user_id":"user-1","amount":149.99}'
```

---

## License

Licensed under the [MIT License](./LICENSE).
