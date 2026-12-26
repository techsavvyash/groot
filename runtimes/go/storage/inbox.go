package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Consume commits an inbox marker and local effects in one transaction. False
// signifies an already-processed message. The callback must only perform
// transaction-bound effects, leaving external I/O to durable jobs.
func Consume(ctx context.Context, db *sql.DB, consumer string, event Event, apply func(context.Context, *sql.Tx, Event) error) (bool, error) {
	if strings.TrimSpace(consumer) == "" || apply == nil {
		return false, errors.New("inbox requires a consumer and transactional callback")
	}
	if err := event.Validate(); err != nil {
		return false, err
	}
	unit := NewSQL(db, sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) *sql.Tx { return tx })
	return Within(ctx, unit, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		claim, err := tx.ExecContext(ctx, `INSERT INTO groot_inbox(consumer,event_id)
			VALUES($1,$2) ON CONFLICT(consumer,event_id) DO NOTHING`, consumer, event.ID)
		if err != nil {
			return false, err
		}
		count, err := claim.RowsAffected()
		if err != nil || count == 0 {
			return false, err
		}
		if err := apply(ctx, tx, event); err != nil {
			return false, err
		}
		return true, nil
	})
}
