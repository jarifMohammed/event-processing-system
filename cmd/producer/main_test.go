package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"event-processing-system/internal/model"
)

type fakePublisher struct {
	key   string
	value []byte
	err   error
	calls int
}

func (f *fakePublisher) Publish(_ context.Context, key string, value []byte) error {
	f.calls++
	f.key = key
	f.value = value
	return f.err
}

func TestOrdersHandler(t *testing.T) {
	t.Parallel()

	t.Run("rejects non-POST methods", func(t *testing.T) {
		t.Parallel()
		pub := &fakePublisher{}
		req := httptest.NewRequest(http.MethodGet, "/orders", nil)
		rec := httptest.NewRecorder()

		newMux(pub).ServeHTTP(rec, req)

		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405, got %d", rec.Code)
		}
		if pub.calls != 0 {
			t.Fatalf("expected no publish call, got %d", pub.calls)
		}
	})

	t.Run("rejects malformed JSON", func(t *testing.T) {
		t.Parallel()
		pub := &fakePublisher{}
		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{`))
		rec := httptest.NewRecorder()

		newMux(pub).ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("rejects empty user_id or non-positive amount", func(t *testing.T) {
		t.Parallel()
		cases := []string{
			`{"user_id":"","amount":10}`,
			`{"user_id":"   ","amount":10}`,
			`{"user_id":"u1","amount":0}`,
			`{"user_id":"u1","amount":-5}`,
		}
		for _, body := range cases {
			pub := &fakePublisher{}
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body))
			rec := httptest.NewRecorder()

			newMux(pub).ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body %s: expected 400, got %d", body, rec.Code)
			}
		}
	})

	t.Run("returns 500 when publish fails", func(t *testing.T) {
		t.Parallel()
		pub := &fakePublisher{err: errors.New("broker unavailable")}
		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"user_id":"u1","amount":42}`))
		rec := httptest.NewRecorder()

		newMux(pub).ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", rec.Code)
		}
	})

	t.Run("publishes OrderEvent keyed by event_id", func(t *testing.T) {
		t.Parallel()
		pub := &fakePublisher{}
		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"user_id":"user-7","amount":99.5}`))
		rec := httptest.NewRecorder()

		newMux(pub).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if pub.calls != 1 {
			t.Fatalf("expected 1 publish call, got %d", pub.calls)
		}

		var resp map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp["status"] != "success" || resp["event_id"] == "" {
			t.Fatalf("unexpected response: %#v", resp)
		}

		var event model.OrderEvent
		if err := json.Unmarshal(pub.value, &event); err != nil {
			t.Fatalf("decode published event: %v", err)
		}
		if pub.key != resp["event_id"] || event.EventID != resp["event_id"] {
			t.Fatalf("event id mismatch: key=%q event=%q resp=%q", pub.key, event.EventID, resp["event_id"])
		}
		if event.UserID != "user-7" || event.Amount != 99.5 {
			t.Fatalf("unexpected event payload: %#v", event)
		}
	})

	t.Run("reuses Idempotency-Key header as event_id across client retries", func(t *testing.T) {
		t.Parallel()
		pub := &fakePublisher{}
		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"user_id":"user-9","amount":12}`))
		req.Header.Set("Idempotency-Key", "req-abc-123")
		rec := httptest.NewRecorder()

		newMux(pub).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if pub.key != "req-abc-123" {
			t.Fatalf("expected kafka key req-abc-123, got %q", pub.key)
		}
		var resp map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp["event_id"] != "req-abc-123" {
			t.Fatalf("expected event_id req-abc-123, got %q", resp["event_id"])
		}
	})

	t.Run("rejects overly long Idempotency-Key header", func(t *testing.T) {
		t.Parallel()
		pub := &fakePublisher{}
		req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"user_id":"user-9","amount":12}`))
		req.Header.Set("Idempotency-Key", strings.Repeat("a", 129))
		rec := httptest.NewRecorder()

		newMux(pub).ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
		if pub.calls != 0 {
			t.Fatalf("expected no publish call, got %d", pub.calls)
		}
	})

	t.Run("healthz returns ok", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()

		newMux(&fakePublisher{}).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}
