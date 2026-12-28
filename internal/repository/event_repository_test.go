package repository

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"event-processing-system/internal/model"

	"github.com/jackc/pgx/v5/pgconn"
)

type stubExecer struct {
	err     error
	gotCtx  context.Context
	gotSQL  string
	gotArgs []any
}

func (s *stubExecer) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	s.gotCtx = ctx
	s.gotSQL = sql
	s.gotArgs = args
	return pgconn.CommandTag{}, s.err
}

func TestEventRepositoryInsert(t *testing.T) {
	t.Parallel()

	sample := model.OrderEvent{
		EventID:   "evt-123",
		UserID:    "user-1",
		Amount:    49.95,
		CreatedAt: time.Now(),
	}

	tests := []struct {
		name    string
		dbErr   error
		wantErr bool
	}{
		{name: "inserts event successfully"},
		{name: "treats unique violation as idempotent success", dbErr: &pgconn.PgError{Code: "23505"}},
		{name: "treats wrapped unique violation as idempotent success", dbErr: fmt.Errorf("wrap: %w", &pgconn.PgError{Code: "23505"})},
		{name: "propagates transient database error", dbErr: errors.New("connection reset"), wantErr: true},
		{name: "propagates non-unique postgres error", dbErr: &pgconn.PgError{Code: "08006"}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.WithValue(context.Background(), struct{}{}, "trace-id")
			db := &stubExecer{err: tc.dbErr}
			repo := &EventRepository{DB: db}

			err := repo.Insert(ctx, sample)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Insert() error = %v, wantErr %v", err, tc.wantErr)
			}
			if db.gotCtx != ctx {
				t.Fatal("expected caller context to be propagated to DB.Exec")
			}
			if len(db.gotArgs) != 3 || db.gotArgs[0] != sample.EventID || db.gotArgs[1] != sample.UserID || db.gotArgs[2] != sample.Amount {
				t.Fatalf("unexpected query args: %#v", db.gotArgs)
			}
		})
	}
}
