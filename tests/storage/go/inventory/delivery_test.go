package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/techsavvyash/groot/runtimes/go/storage"
)

func outboxEvent(id, workspace string, version int64) storage.Event {
	payload, _ := json.Marshal(EventPayload{SKU: "red", Units: 1, Available: 10 - version, Version: version})
	return storage.Event{ID: id, Workspace: workspace, Type: "inventory.reserved", Version: 1, Payload: payload}
}

func enqueue(t *testing.T, db *sql.DB, event storage.Event) {
	t.Helper()
	u := storage.NewSQL(db, sql.TxOptions{}, func(tx *sql.Tx) *sql.Tx { return tx })
	if err := u.With(t.Context(), func(ctx context.Context, tx *sql.Tx) error { return storage.Enqueue(ctx, tx, event) }); err != nil {
		t.Fatal(err)
	}
}

func TestOutboxScheduledFirstDelivery(t *testing.T) {
	db := testDatabase(t, nil)
	ctx := t.Context()
	unit := storage.NewSQL(db, sql.TxOptions{}, func(tx *sql.Tx) *sql.Tx { return tx })
	queue := storage.NewOutbox(db)
	event := outboxEvent("reminder", "north", 1)
	// Include a non-UTC offset and a fractional microsecond that crosses a second.
	at := time.Date(2099, 5, 1, 12, 0, 0, 999999999, time.FixedZone("IST", 19800))
	schedule := func(ctx context.Context, tx *sql.Tx) error {
		return storage.Enqueue(ctx, tx, event, storage.EnqueueOptions{DeliverAfter: at})
	}
	abort := errors.New("abort scheduled transaction")
	if err := unit.With(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := schedule(ctx, tx); err != nil {
			return err
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	// The same ID can be inserted after a rollback.
	if err := unit.With(ctx, schedule); err != nil {
		t.Fatal(err)
	}
	if err := unit.With(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return storage.Enqueue(ctx, tx, outboxEvent("past", "north", 2), storage.EnqueueOptions{DeliverAfter: time.Unix(0, 0)})
	}); err != nil {
		t.Fatal(err)
	}
	enqueue(t, db, outboxEvent("now", "north", 3))
	due, err := queue.Claim(ctx, 10, time.Minute)
	if err != nil || len(due) != 2 || due[0].Event.ID == event.ID || due[1].Event.ID == event.ID {
		t.Fatalf("claims before scheduled time = %+v %v", due, err)
	}
	for _, lease := range due {
		if err := queue.Acknowledge(ctx, lease); err != nil {
			t.Fatal(err)
		}
	}
	if err := queue.Replay(ctx, event.ID, "operator", "test"); !errors.Is(err, storage.ErrNotReplayable) {
		t.Fatalf("replay bypassed schedule: %v", err)
	}
	var saved time.Time
	var attempts int
	var untouched bool
	err = db.QueryRowContext(ctx, `SELECT available_at,attempts,lease_token IS NULL AND lease_until IS NULL FROM groot_outbox WHERE event_id=$1`, event.ID).Scan(&saved, &attempts, &untouched)
	if err != nil || !saved.Equal(at.Add(time.Nanosecond)) || attempts != 0 || !untouched {
		t.Fatalf("scheduled row = %v %d %t %v", saved, attempts, untouched, err)
	}
	execSQL(t, db, `UPDATE groot_outbox SET available_at=statement_timestamp() WHERE event_id='reminder'`)
	next := storage.NewOutbox(db)
	due, err = next.Claim(ctx, 10, time.Minute)
	if err != nil || len(due) != 1 || due[0].Attempts != 1 || due[0].Event.ID != event.ID {
		t.Fatalf("first delivery after restart = %+v %v", due, err)
	}
	if err := next.Fail(ctx, due[0], storage.Failure{Code: "delivery.retry", Delay: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if again, err := next.Claim(ctx, 1, time.Minute); err != nil || len(again) != 0 {
		t.Fatalf("retry delay ignored: %+v %v", again, err)
	}
}

func TestOutboxLeaseFencesAndReplay(t *testing.T) {
	db := testDatabase(t, nil)
	queue := storage.NewOutbox(db)
	event := outboxEvent("stable-event", "north", 1)
	enqueue(t, db, event)
	first, err := queue.Claim(t.Context(), 1, time.Minute)
	if err != nil || len(first) != 1 || first[0].Attempts != 1 {
		t.Fatalf("first lease = %+v %v", first, err)
	}
	other, err := queue.Claim(t.Context(), 1, time.Minute)
	if err != nil || len(other) != 0 {
		t.Fatalf("fresh lease reclaimed: %+v %v", other, err)
	}
	execSQL(t, db, `UPDATE groot_outbox SET lease_until=statement_timestamp()-interval '1 second'`)
	next, err := queue.Claim(t.Context(), 1, time.Minute)
	if err != nil || len(next) != 1 || next[0].Attempts != 2 || next[0].Token == first[0].Token || next[0].Event.ID != event.ID {
		t.Fatalf("expired lease did not reclaim with a fresh fence: %+v %v", next, err)
	}
	if err := queue.Acknowledge(t.Context(), first[0]); !errors.Is(err, storage.ErrLeaseLost) {
		t.Fatalf("stale acknowledgement = %v", err)
	}
	if err := queue.Fail(t.Context(), first[0], storage.Failure{Code: "delivery.retry"}); !errors.Is(err, storage.ErrLeaseLost) {
		t.Fatalf("stale retry = %v", err)
	}
	if err := queue.Fail(t.Context(), next[0], storage.Failure{Code: "delivery.invalid", Quarantine: true}); err != nil {
		t.Fatal(err)
	}
	if work, err := queue.Claim(t.Context(), 1, time.Minute); err != nil || len(work) != 0 {
		t.Fatalf("quarantine leaked into claims: %+v %v", work, err)
	}
	if err := queue.Replay(t.Context(), event.ID, "operator", "validated corrections"); err != nil {
		t.Fatal(err)
	}
	again, err := queue.Claim(t.Context(), 1, time.Minute)
	if err != nil || len(again) != 1 || again[0].Event.ID != event.ID || again[0].Attempts != 1 {
		t.Fatalf("replay lost stable identity: %+v %v", again, err)
	}
	if err := queue.Acknowledge(t.Context(), again[0]); err != nil {
		t.Fatal(err)
	}
	if err := queue.Acknowledge(t.Context(), again[0]); !errors.Is(err, storage.ErrLeaseLost) {
		t.Fatalf("repeat acknowledgement = %v", err)
	}
	var attempts int
	var actor string
	if err := db.QueryRowContext(t.Context(), `SELECT actor, previous_attempts FROM groot_replay_audit WHERE event_id=$1`, event.ID).Scan(&actor, &attempts); err != nil || actor != "operator" || attempts != 2 {
		t.Fatalf("replay audit = %q %d %v", actor, attempts, err)
	}
}

func TestOutboxParallelClaimsAndBoundedRetry(t *testing.T) {
	db := testDatabase(t, nil)
	queue := storage.NewOutbox(db)
	for _, id := range []string{"one", "two", "three", "four"} {
		enqueue(t, db, outboxEvent(id, "north", 1))
	}
	var group sync.WaitGroup
	claims := make(chan []storage.Lease, 2)
	for range 2 {
		group.Go(func() {
			items, err := queue.Claim(t.Context(), 2, time.Minute)
			if err != nil {
				t.Error(err)
			}
			claims <- items
		})
	}
	group.Wait()
	close(claims)
	seen := map[string]bool{}
	for batch := range claims {
		for _, lease := range batch {
			if seen[lease.Event.ID] {
				t.Fatalf("same event claimed by both workers: %s", lease.Event.ID)
			}
			seen[lease.Event.ID] = true
			if err := queue.Acknowledge(t.Context(), lease); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(seen) != 4 {
		t.Fatalf("parallel claim omitted work: %v", seen)
	}
	event := outboxEvent("transient", "north", 1)
	enqueue(t, db, event)
	relay := storage.Relay{Queue: queue, Publisher: storage.PublishFunc(func(context.Context, storage.Event) error { return errors.New("private broker cause") }),
		BatchSize: 1, LeaseDuration: time.Minute, Retry: storage.RetryPolicy{Base: time.Second, Max: 10 * time.Second, MaxAttempts: 2, Jitter: func(window time.Duration) time.Duration { return window }}}
	retry, err := relay.RunOnce(t.Context())
	if err != nil || retry.Retrying != 1 {
		t.Fatalf("transient output: %+v %v", retry, err)
	}
	var code string
	var future bool
	if err := db.QueryRowContext(t.Context(), `SELECT failure_code,available_at>statement_timestamp() FROM groot_outbox WHERE event_id=$1`, event.ID).Scan(&code, &future); err != nil || code != "delivery.retry" || !future {
		t.Fatalf("retry classification is not safe or bounded: %q %v %v", code, future, err)
	}
	execSQL(t, db, `UPDATE groot_outbox SET available_at=statement_timestamp() WHERE event_id='transient'`)
	last, err := relay.RunOnce(t.Context())
	if err != nil || last.Quarantined != 1 {
		t.Fatalf("exhausted delivery = %+v %v", last, err)
	}
	enqueue(t, db, outboxEvent("uncertain", "north", 1))
	relay.Publisher = storage.PublishFunc(func(context.Context, storage.Event) error { return storage.ErrUncertainEffect })
	last, err = relay.RunOnce(t.Context())
	if err != nil || last.Quarantined != 1 {
		t.Fatalf("external uncertainty not preserved: %+v %v", last, err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT failure_code FROM groot_outbox WHERE event_id='uncertain'`).Scan(&code); err != nil || code != "delivery.uncertain" {
		t.Fatalf("uncertain outcome not recorded for reconciliation: %q %v", code, err)
	}
}

func TestUncertainDeliveryRequiresReconciliation(t *testing.T) {
	db := testDatabase(t, nil)
	queue := storage.NewOutbox(db)
	ctx := t.Context()
	for _, id := range []string{"applied", "absent"} {
		enqueue(t, db, outboxEvent(id, "north", 1))
	}
	execSQL(t, db, `UPDATE groot_outbox SET quarantined_at=statement_timestamp(),failure_code='delivery.uncertain'`)
	if err := queue.Replay(ctx, "applied", "operator", "unsafe"); !errors.Is(err, storage.ErrNotReplayable) {
		t.Fatalf("unverified replay = %v", err)
	}
	if err := queue.Reconcile(ctx, "applied", "operator", "broker receipt", storage.ConfirmedApplied); err != nil {
		t.Fatal(err)
	}
	if err := queue.Replay(ctx, "applied", "operator", "already confirmed"); !errors.Is(err, storage.ErrNotReplayable) {
		t.Fatalf("confirmed applied work was eligible for replay: %v", err)
	}
	if err := queue.Reconcile(ctx, "absent", "operator", "broker confirmed absent", storage.ConfirmedNotApplied); err != nil {
		t.Fatal(err)
	}
	if err := queue.Reconcile(ctx, "absent", "operator", "repeat decision", storage.ConfirmedNotApplied); !errors.Is(err, storage.ErrNotReplayable) {
		t.Fatalf("duplicate reconciliation = %v", err)
	}
	var decisions, replays int
	err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM groot_reconciliation_audit),
        (SELECT count(*) FROM groot_replay_audit)`).Scan(&decisions, &replays)
	if err != nil || decisions != 2 || replays != 1 {
		t.Fatalf("operator audit counts = %d, %d: %v", decisions, replays, err)
	}
	claims, err := queue.Claim(ctx, 10, time.Minute)
	if err != nil || len(claims) != 1 || claims[0].Event.ID != "absent" {
		t.Fatalf("reconciled claims = %+v %v", claims, err)
	}
}

func TestInboxRollbackDuplicateAndLateProjection(t *testing.T) {
	db := testDatabase(t, nil)
	event := outboxEvent("newer", "north", 2)
	_, err := storage.Consume(t.Context(), db, ProjectionConsumer, event, func(ctx context.Context, tx *sql.Tx, _ storage.Event) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO inventory_projection(workspace,sku,available,version) VALUES ('north','red',0,8)`); err != nil {
			return err
		}
		return errors.New("fixture faults after writing a projection")
	})
	if err == nil {
		t.Fatal("broken consumer committed")
	}
	var inbox, projection int
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM groot_inbox),(SELECT count(*) FROM inventory_projection)`).Scan(&inbox, &projection); err != nil || inbox != 0 || projection != 0 {
		t.Fatalf("inbox and projection diverged on failure: %d %d %v", inbox, projection, err)
	}
	var group sync.WaitGroup
	results := make(chan bool, 2)
	for range 2 {
		group.Go(func() {
			applied, err := Project(t.Context(), db, event)
			if err != nil {
				t.Error(err)
			}
			results <- applied
		})
	}
	group.Wait()
	close(results)
	applied := 0
	for result := range results {
		if result {
			applied++
		}
	}
	if applied != 1 {
		t.Fatalf("duplicate applied %d times", applied)
	}
	if _, err := Project(t.Context(), db, outboxEvent("older", "north", 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := Project(t.Context(), db, outboxEvent("south", "south", 1)); err != nil {
		t.Fatal(err)
	}
	var north, south int64
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT version FROM inventory_projection WHERE workspace='north'),
		(SELECT version FROM inventory_projection WHERE workspace='south')`).Scan(&north, &south); err != nil || north != 2 || south != 1 {
		t.Fatalf("projection lowered version or crossed workspace: %d %d %v", north, south, err)
	}
}

type losePublishAcknowledgement struct {
	*storage.Outbox
	lost bool
}

func (q *losePublishAcknowledgement) Acknowledge(ctx context.Context, lease storage.Lease) error {
	if !q.lost {
		q.lost = true
		return errors.New("lost database acknowledgement after publishing")
	}
	return q.Outbox.Acknowledge(ctx, lease)
}

func TestRelayRedeliversStableEventAfterLostAcknowledgement(t *testing.T) {
	db := testDatabase(t, nil)
	enqueue(t, db, outboxEvent("stable", "north", 3))
	// A single connection proves publish runs after the claim transaction.
	db.SetMaxOpenConns(1)
	queue := &losePublishAcknowledgement{Outbox: storage.NewOutbox(db)}
	var published []string
	relay := storage.Relay{
		Queue: queue, BatchSize: 1, LeaseDuration: time.Minute, Retry: storage.RetryPolicy{Base: time.Second, Max: time.Minute, MaxAttempts: 3},
		Publisher: storage.PublishFunc(func(ctx context.Context, event storage.Event) error {
			published = append(published, event.ID)
			_, err := Project(ctx, db, event)
			return err
		}),
	}
	if first, err := relay.RunOnce(t.Context()); err == nil || first.Published != 0 {
		t.Fatalf("lost ack accepted: %+v %v", first, err)
	}
	execSQL(t, db, `UPDATE groot_outbox SET lease_until=statement_timestamp()-interval '1 second' WHERE event_id='stable'`)
	if second, err := relay.RunOnce(t.Context()); err != nil || second.Published != 1 {
		t.Fatalf("redelivery did not succeed: %+v %v", second, err)
	}
	if len(published) != 2 || published[0] != "stable" || published[1] != "stable" {
		t.Fatalf("redelivery changed event identity: %v", published)
	}
	var processed, version int
	err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM groot_inbox),(SELECT version FROM inventory_projection WHERE workspace='north')`).Scan(&processed, &version)
	if err != nil || processed != 1 || version != 3 {
		t.Fatalf("duplicate delivery duplicated effects: %d %d %v", processed, version, err)
	}
}

func TestRelayQuarantinesDeadlineBeforeSlowPublisherReturns(t *testing.T) {
	db := testDatabase(t, nil)
	queue := storage.NewOutbox(db)
	const leaseDuration = 2 * time.Second
	event := outboxEvent("slow-deadline", "north", 1)
	enqueue(t, db, event)
	relay := storage.Relay{
		Queue: queue, BatchSize: 1, LeaseDuration: leaseDuration,
		Retry: storage.RetryPolicy{Base: time.Second, Max: time.Second, MaxAttempts: 3},
		Publisher: storage.PublishFunc(func(ctx context.Context, _ storage.Event) error {
			<-ctx.Done()
			// Simulate downstream work that delays returning beyond the full
			// lease even after the request context expires.
			time.Sleep(700 * time.Millisecond)
			return ctx.Err()
		}),
	}
	report, err := relay.RunOnce(t.Context())
	if err != nil || report.Quarantined != 1 || report.LeaseLost != 0 || report.Retrying != 0 {
		t.Fatalf("deadline report = %+v, %v", report, err)
	}
	assertUncertain := func(id string) {
		t.Helper()
		var code string
		var quarantined, released bool
		err := db.QueryRowContext(t.Context(), `SELECT failure_code,
			quarantined_at IS NOT NULL, lease_token IS NULL FROM groot_outbox WHERE event_id=$1`, id).
			Scan(&code, &quarantined, &released)
		if err != nil || code != "delivery.uncertain" || !quarantined || !released {
			t.Fatalf("durable deadline decision = %q,%t,%t: %v", code, quarantined, released, err)
		}
		if claims, err := queue.Claim(t.Context(), 1, leaseDuration); err != nil || len(claims) != 0 {
			t.Fatalf("ambiguous delivery was automatically retried: %+v, %v", claims, err)
		}
	}
	assertUncertain(event.ID)
	event = outboxEvent("downstream-deadline", "north", 1)
	enqueue(t, db, event)
	relay.Publisher = storage.PublishFunc(func(context.Context, storage.Event) error { return context.DeadlineExceeded })
	if report, err := relay.RunOnce(t.Context()); err != nil || report.Quarantined != 1 {
		t.Fatalf("downstream deadline = %+v, %v", report, err)
	}
	assertUncertain(event.ID)
}
