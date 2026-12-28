package repository

import (
	"context"
	"errors"

	"event-processing-system/internal/model"

	"github.com/jackc/pgx/v5/pgconn"
)

const uniqueViolationCode = "23505"

// DBExecer abstracts the subset of pgxpool.Pool used by EventRepository so
// persistence behavior can be unit-tested without a live database.
type DBExecer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

type EventRepository struct {
	DB DBExecer
}

func (r *EventRepository) Insert(ctx context.Context, event model.OrderEvent) error {
	_, err := r.DB.Exec(ctx,
		"INSERT INTO processed_events (event_id, user_id, amount) VALUES ($1, $2, $3)",
		event.EventID, event.UserID, event.Amount,
	)
	if err != nil {
		if isDuplicateKeyErr(err) {
			return nil
		}
		return err
	}

	return nil
}

func isDuplicateKeyErr(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == uniqueViolationCode
}
