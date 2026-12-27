package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

// Event is the durable envelope published by a service.
type Event struct {
	ID        string
	Workspace string
	Type      string
	Version   int
	Payload   json.RawMessage
	CreatedAt time.Time
}

func (event Event) Validate() error {
	if strings.TrimSpace(event.ID) == "" || strings.TrimSpace(event.Workspace) == "" || strings.TrimSpace(event.Type) == "" || event.Version < 1 {
		return errors.New("invalid outbox envelope identity or version")
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(event.Payload, &object); err != nil || object == nil {
		return errors.New("outbox payload must be a JSON object")
	}
	return nil
}

// EnqueueOptions controls first delivery without changing the published event.
type EnqueueOptions struct {
	// DeliverAfter is the earliest instant the relay may claim the event.
	// Zero or a past time makes it eligible as soon as the transaction commits.
	DeliverAfter time.Time
}

// Enqueue appends an event in an application-owned transaction. Supply at most
// one set of options. Retries use the relay's normal backoff.
func Enqueue(ctx context.Context, tx *sql.Tx, event Event, options ...EnqueueOptions) error {
	if err := event.Validate(); err != nil {
		return err
	}
	if len(options) > 1 {
		return errors.New("outbox enqueue accepts at most one options value")
	}
	var after *time.Time
	if len(options) == 1 && !options[0].DeliverAfter.IsZero() {
		at := options[0].DeliverAfter.UTC()
		// PostgreSQL stores microseconds. Do not let driver truncation make a
		// reminder eligible before the requested instant.
		if base := at.Truncate(time.Microsecond); base.Before(at) {
			at = base.Add(time.Microsecond)
		}
		if at.Year() < 1 || at.Year() > 9999 {
			return errors.New("outbox deliver-after must be in UTC years 1 through 9999")
		}
		after = &at
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO groot_outbox(event_id,workspace,event_type,event_version,payload,available_at)
		VALUES ($1,$2,$3,$4,$5::jsonb,GREATEST(CURRENT_TIMESTAMP,$6::timestamptz))`,
		event.ID, event.Workspace, event.Type, event.Version, []byte(event.Payload), after)
	return err
}

// Lease is one fenced delivery attempt. A later claim receives a new token.
type Lease struct {
	Event    Event
	Token    string
	Until    time.Time
	Attempts int
}

var (
	ErrLeaseLost     = errors.New("outbox lease is no longer current")
	ErrNotReplayable = errors.New("outbox event is not eligible for replay")
)

type Outbox struct{ db *sql.DB }

func NewOutbox(db *sql.DB) *Outbox { return &Outbox{db: db} }

// Claim leases due work in a short native transaction. Database time controls
// lease eligibility across replicas.
func (o *Outbox) Claim(ctx context.Context, limit int, leaseFor time.Duration) ([]Lease, error) {
	if limit <= 0 || leaseFor < time.Microsecond {
		return nil, errors.New("outbox claim requires a positive batch and lease duration")
	}
	rows, err := o.db.QueryContext(ctx, `
		WITH due AS (
			SELECT event_id FROM groot_outbox
			WHERE published_at IS NULL AND quarantined_at IS NULL AND available_at <= statement_timestamp()
			  AND (lease_until IS NULL OR lease_until <= statement_timestamp())
			ORDER BY available_at,created_at,event_id
			FOR UPDATE SKIP LOCKED
			LIMIT $1
		), leased AS (
			UPDATE groot_outbox item
			SET lease_token=$2 || ':' || item.event_id,
				lease_until=statement_timestamp() + $3 * interval '1 microsecond',
				attempts=item.attempts+1
			FROM due WHERE item.event_id=due.event_id
			RETURNING item.*
		)
		SELECT event_id,workspace,event_type,event_version,payload,created_at,lease_token,lease_until,attempts
		FROM leased ORDER BY available_at,created_at,event_id`, limit, rand.Text(), leaseFor.Microseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Lease, 0)
	for rows.Next() {
		var lease Lease
		if err := rows.Scan(&lease.Event.ID, &lease.Event.Workspace, &lease.Event.Type, &lease.Event.Version,
			&lease.Event.Payload, &lease.Event.CreatedAt, &lease.Token, &lease.Until, &lease.Attempts); err != nil {
			return nil, err
		}
		result = append(result, lease)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (o *Outbox) Acknowledge(ctx context.Context, lease Lease) error {
	result, err := o.db.ExecContext(ctx, `UPDATE groot_outbox
		SET published_at=statement_timestamp(),lease_token=NULL,lease_until=NULL,failure_code=NULL
		WHERE event_id=$1 AND lease_token=$2 AND lease_until>statement_timestamp()
			AND published_at IS NULL AND quarantined_at IS NULL`, lease.Event.ID, lease.Token)
	return leaseUpdate(result, err)
}

var failureCode = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

// Failure carries a stable classification; it does not carry a raw error.
type Failure struct {
	Code       string
	Quarantine bool
	Delay      time.Duration
}

func (o *Outbox) Fail(ctx context.Context, lease Lease, failure Failure) error {
	if !failureCode.MatchString(failure.Code) || failure.Delay < 0 {
		return errors.New("invalid outbox failure classification")
	}
	result, err := o.db.ExecContext(ctx, `UPDATE groot_outbox
		SET quarantined_at=CASE WHEN $3 THEN statement_timestamp() ELSE NULL END,
			available_at=CASE WHEN $3 THEN available_at ELSE statement_timestamp() + $5 * interval '1 microsecond' END,
			failure_code=$4,lease_token=NULL,lease_until=NULL
		WHERE event_id=$1 AND lease_token=$2 AND lease_until>statement_timestamp()
			AND published_at IS NULL AND quarantined_at IS NULL`,
		lease.Event.ID, lease.Token, failure.Quarantine, failure.Code, failure.Delay.Microseconds())
	return leaseUpdate(result, err)
}

func leaseUpdate(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return ErrLeaseLost
	}
	return err
}

// Replay makes completed or quarantined work eligible again, preserving its
// logical event ID and recording the authorized operator and reason.
func (o *Outbox) Replay(ctx context.Context, eventID, actor, reason string) error {
	if strings.TrimSpace(eventID) == "" || strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "" {
		return errors.New("replay requires an event ID, actor and reason")
	}
	unit := NewSQL(o.db, sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) *sql.Tx { return tx })
	return unit.With(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var attempts int
		err := tx.QueryRowContext(ctx, `SELECT attempts FROM groot_outbox WHERE event_id=$1
			AND (published_at IS NOT NULL OR (quarantined_at IS NOT NULL
                AND failure_code IS DISTINCT FROM 'delivery.uncertain'))
            FOR UPDATE`, eventID).Scan(&attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotReplayable
		}
		if err != nil {
			return err
		}
		// Read the audit after taking the event lock so this statement sees
		// a reconciliation that committed while Replay waited on that lock.
		var confirmed bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM groot_reconciliation_audit
            WHERE event_id=$1 AND decision='confirmed-applied')`, eventID).Scan(&confirmed)
		if err != nil {
			return err
		}
		if confirmed {
			return ErrNotReplayable
		}
		return replay(ctx, tx, eventID, actor, reason, attempts)
	})
}

// Reconciliation is the operator's verified outcome for an uncertain delivery.
type Reconciliation string

const (
	ConfirmedApplied    Reconciliation = "confirmed-applied"
	ConfirmedNotApplied Reconciliation = "confirmed-not-applied"
)

// Reconcile records a verified outcome for uncertain, quarantined work.
// Confirmation that the effect was applied completes the event. Confirmation
// that it was never applied atomically authorizes and audits a replay.
func (o *Outbox) Reconcile(ctx context.Context, eventID, actor, reason string, decision Reconciliation) error {
	if strings.TrimSpace(eventID) == "" || strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "" {
		return errors.New("reconciliation requires an event ID, actor and reason")
	}
	if decision != ConfirmedApplied && decision != ConfirmedNotApplied {
		return errors.New("reconciliation requires a confirmed delivery outcome")
	}
	unit := NewSQL(o.db, sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) *sql.Tx { return tx })
	return unit.With(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var attempts int
		err := tx.QueryRowContext(ctx, `SELECT attempts FROM groot_outbox WHERE event_id=$1
            AND quarantined_at IS NOT NULL AND failure_code='delivery.uncertain' FOR UPDATE`, eventID).Scan(&attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotReplayable
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO groot_reconciliation_audit(event_id,actor,reason,decision)
            VALUES($1,$2,$3,$4)`, eventID, actor, reason, decision); err != nil {
			return err
		}
		if decision == ConfirmedNotApplied {
			return replay(ctx, tx, eventID, actor, reason, attempts)
		}
		_, err = tx.ExecContext(ctx, `UPDATE groot_outbox SET published_at=statement_timestamp(),
            quarantined_at=NULL,failure_code=NULL WHERE event_id=$1`, eventID)
		return err
	})
}

func replay(ctx context.Context, tx *sql.Tx, eventID, actor, reason string, attempts int) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO groot_replay_audit(event_id,actor,reason,previous_attempts)
        VALUES($1,$2,$3,$4)`, eventID, actor, reason, attempts); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE groot_outbox SET attempts=0, available_at=statement_timestamp(),
        published_at=NULL,quarantined_at=NULL,failure_code=NULL WHERE event_id=$1`, eventID)
	return err
}
