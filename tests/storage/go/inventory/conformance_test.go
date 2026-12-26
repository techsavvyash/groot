package inventory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/techsavvyash/groot/runtimes/go/storage"
)

type scenarios struct {
	Version   int
	Operation string
	Seed      []Stock
	Cases     []struct {
		Case
		Name   string
		Expect struct {
			Result
			Commits int
		}
	}
	Final []Stock
}

func readScenarios(t *testing.T) scenarios {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "scenarios.json"))
	if err != nil {
		t.Fatal(err)
	}
	var result scenarios
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if result.Operation != Operation || result.Version != 1 {
		t.Fatalf("unexpected shared fixture version: %d %s", result.Version, result.Operation)
	}
	return result
}

func TestMemoryScenarios(t *testing.T) {
	fixture := readScenarios(t)
	service, memory := NewMemory(fixture.Seed)
	runCases(t, fixture, service, func() ([]Stock, [3]int) {
		current := memory.Snapshot()
		return current.Stock(), [3]int{len(current.Receipts), len(current.Audit), len(current.Events)}
	})
}

func TestPostgresScenarios(t *testing.T) {
	fixture := readScenarios(t)
	db := testDatabase(t, fixture.Seed)
	runCases(t, fixture, Postgres(db), func() ([]Stock, [3]int) { return databaseSnapshot(t, db) })
	for _, kind := range []string{"inventory.reserved"} {
		var payload EventPayload
		var raw []byte
		var version int
		if err := db.QueryRowContext(t.Context(), `SELECT event_version,payload FROM groot_outbox WHERE event_type=$1 ORDER BY created_at LIMIT 1`, kind).Scan(&version, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &payload); err != nil || version != 1 || payload != (EventPayload{SKU: "red", Units: 3, Available: 7, Version: 1}) {
			t.Fatalf("invalid durable event: %s (v%d): %v", raw, version, err)
		}
	}
}

func runCases(t *testing.T, fixture scenarios, service Service, snapshot func() ([]Stock, [3]int)) {
	t.Helper()
	for _, item := range fixture.Cases {
		t.Run(item.Name, func(t *testing.T) {
			got, err := service.Reserve(t.Context(), item.Case)
			if err != nil || !reflect.DeepEqual(got, item.Expect.Result) {
				gotJSON, _ := json.Marshal(got)
				wantJSON, _ := json.Marshal(item.Expect.Result)
				t.Fatalf("result = %s, %v, want %s", gotJSON, err, wantJSON)
			}
			_, counts := snapshot()
			want := [3]int{item.Expect.Commits, item.Expect.Commits, item.Expect.Commits}
			if counts != want {
				t.Fatalf("receipt, audit and outbox counts = %v, want %v", counts, want)
			}
		})
	}
	if state, _ := snapshot(); !reflect.DeepEqual(state, fixture.Final) {
		t.Fatalf("final stock = %+v, want %+v", state, fixture.Final)
	}
}

func testDatabase(t *testing.T, seed []Stock) *sql.DB {
	t.Helper()
	dsn := os.Getenv("GROOT_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("run through tests/storage/postgres.py for a private temporary cluster")
	}
	base, err := OpenIsolated(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	schema := "go_test_" + strings.ToLower(rand.Text())
	if _, err := base.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := base.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	db, err := OpenIsolated(t.Context(), parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(8)
	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", "001_inventory.sql"))
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, db, storage.PostgresSchema()+"\n"+string(migration))
	for _, stock := range seed {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO inventory_stock(workspace,sku,available,version) VALUES ($1,$2,$3,$4)`, stock.Workspace, stock.SKU, stock.Available, stock.Version); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func execSQL(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query); err != nil {
		t.Fatal(err)
	}
}

func databaseSnapshot(t *testing.T, db *sql.DB) ([]Stock, [3]int) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT workspace,sku,available,version FROM inventory_stock ORDER BY workspace,sku`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var stock []Stock
	for rows.Next() {
		var item Stock
		if err := rows.Scan(&item.Workspace, &item.SKU, &item.Available, &item.Version); err != nil {
			t.Fatal(err)
		}
		stock = append(stock, item)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var receipt, audit, outbox int
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM inventory_receipts), (SELECT count(*) FROM inventory_audit), (SELECT count(*) FROM groot_outbox)`).Scan(&receipt, &audit, &outbox); err != nil {
		t.Fatal(err)
	}
	return stock, [3]int{receipt, audit, outbox}
}

func request(actor, key string) Case {
	return Case{Actor: actor, Workspace: "north", Authorized: true, Intent: Intent{Key: key, SKU: "red", Units: 3, Version: 0}}
}

type interceptUnit struct {
	inner UnitOfWork
	wrap  func(Transaction) Transaction
}

func (u interceptUnit) With(ctx context.Context, fn func(context.Context, Transaction) error) error {
	return u.inner.With(ctx, func(ctx context.Context, ports Transaction) error { return fn(ctx, u.wrap(ports)) })
}

type interceptedSave struct {
	Transaction
	before func(context.Context) error
}

func (s interceptedSave) Update(ctx context.Context, prior Stock, units int64) (Stock, bool, error) {
	if err := s.before(ctx); err != nil {
		return Stock{}, false, err
	}
	return s.Transaction.Update(ctx, prior, units)
}

func TestPostgresConcurrentGuardedUpdate(t *testing.T) {
	db := testDatabase(t, []Stock{{Workspace: "north", SKU: "red", Available: 10}})
	service := Postgres(db)
	entered := make(chan int, 2)
	release := make(chan struct{})
	service.Unit = interceptUnit{inner: service.Unit, wrap: func(tx Transaction) Transaction {
		return interceptedSave{Transaction: tx, before: func(ctx context.Context) error {
			var pid int
			if err := tx.(postgresTransaction).tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
				return err
			}
			entered <- pid
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	outcomes := make(chan string, 2)
	for _, actor := range []string{"alex", "jules"} {
		go func(actor string) {
			result, err := service.Reserve(ctx, request(actor, "one"))
			if err != nil {
				outcomes <- "unexpected error"
				return
			}
			outcomes <- result.Outcome
		}(actor)
	}
	var pids []int
	for range 2 {
		select {
		case pid := <-entered:
			pids = append(pids, pid)
		case <-ctx.Done():
			t.Fatal("both transactions did not load the same version")
		}
	}
	if pids[0] == pids[1] {
		t.Fatal("concurrency fixture did not use independent connections")
	}
	close(release)
	got := []string{<-outcomes, <-outcomes}
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"committed", "version_conflict"}) {
		t.Fatalf("concurrent writes = %v", got)
	}
	state, counts := databaseSnapshot(t, db)
	if state[0].Available != 7 || state[0].Version != 1 || counts != [3]int{1, 1, 1} {
		t.Fatalf("stale writer changed state: %+v %v", state, counts)
	}
}

type lostAcknowledgement struct {
	inner  UnitOfWork
	once   sync.Once
	commit bool
}

func (u *lostAcknowledgement) With(ctx context.Context, fn func(context.Context, Transaction) error) error {
	first := false
	u.once.Do(func() { first = true })
	if first && !u.commit {
		return ErrUncertain
	}
	err := u.inner.With(ctx, fn)
	if err == nil && first {
		return ErrUncertain
	}
	return err
}

type interceptAudit struct {
	Transaction
	invoke func() error
}

func (p interceptAudit) AppendAudit(ctx context.Context, item Audit) error {
	if err := p.invoke(); err != nil {
		return err
	}
	return p.Transaction.AppendAudit(ctx, item)
}

func TestPostgresLockReplayAndRollback(t *testing.T) {
	db := testDatabase(t, []Stock{{Workspace: "north", SKU: "red", Available: 10}})
	base := Postgres(db)
	execSQL(t, db, `CREATE FUNCTION reject_audit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'fixture refused audit insert'; END $$;
		CREATE TRIGGER reject_audit BEFORE INSERT ON inventory_audit FOR EACH ROW EXECUTE FUNCTION reject_audit()`)
	result, err := base.Reserve(t.Context(), request("alex", "first"))
	if err == nil || result.Outcome != "unavailable" {
		t.Fatalf("forced transactional failure = %+v %v", result, err)
	}
	execSQL(t, db, "DROP TRIGGER reject_audit ON inventory_audit")
	state, counts := databaseSnapshot(t, db)
	if state[0].Available != 10 || state[0].Version != 0 || counts != [3]int{} {
		t.Fatalf("partial writes survived database error: %+v %v", state, counts)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	writing := make(chan struct{})
	release := make(chan struct{})
	first := Service{Unit: interceptUnit{inner: base.Unit, wrap: func(tx Transaction) Transaction {
		return interceptAudit{Transaction: tx, invoke: func() error {
			close(writing)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
	}}}
	done := make(chan Result, 2)
	go func() { result, _ := first.Reserve(ctx, request("alex", "first")); done <- result }()
	select {
	case <-writing:
	case <-ctx.Done():
		t.Fatal("first transaction did not claim its receipt")
	}
	go func() { result, _ := base.Reserve(ctx, request("alex", "first")); done <- result }()
	select {
	case result := <-done:
		t.Fatalf("retry replied before the first transaction committed: %+v", result)
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	a, b := <-done, <-done
	outcomes := []string{a.Outcome, b.Outcome}
	sort.Strings(outcomes)
	if !reflect.DeepEqual(outcomes, []string{"committed", "replayed"}) || a.Available == nil || b.Available == nil || *a.Available != 7 || *b.Available != 7 {
		t.Fatalf("identical retry raced past scoped lock: %+v %+v", a, b)
	}
	_, counts = databaseSnapshot(t, db)
	if counts != [3]int{1, 1, 1} {
		t.Fatalf("duplicate durable writes: %v", counts)
	}
}

func TestPostgresCancellationPanicAndUnknownCommit(t *testing.T) {
	db := testDatabase(t, []Stock{{Workspace: "north", SKU: "red", Available: 10}})
	base := Postgres(db)
	for _, name := range []string{"panic", "cancel"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			service := Service{Unit: interceptUnit{inner: base.Unit, wrap: func(tx Transaction) Transaction {
				return interceptAudit{Transaction: tx, invoke: func() error {
					if name == "panic" {
						panic("fixture panic")
					}
					cancel()
					return ctx.Err()
				}}
			}}}
			func() {
				if name == "panic" {
					defer func() {
						if recover() == nil {
							t.Error("callback panic was swallowed")
						}
					}()
				}
				result, err := service.Reserve(ctx, request("alex", "first"))
				if name != "panic" && (!errors.Is(err, context.Canceled) || result.Outcome != "unavailable") {
					t.Errorf("canceled result = %+v %v", result, err)
				}
			}()
			state, counts := databaseSnapshot(t, db)
			if state[0].Available != 10 || state[0].Version != 0 || counts != [3]int{} {
				t.Fatalf("partial writes survived %s: %+v %v", name, state, counts)
			}
		})
	}
	unknown := Service{Unit: &lostAcknowledgement{inner: base.Unit}}
	result, err := unknown.Reserve(t.Context(), request("alex", "first"))
	if result.Outcome != "uncertain" || !errors.Is(err, ErrUncertain) {
		t.Fatalf("unconfirmed commit = %+v %v", result, err)
	}
	lost := Service{Unit: &lostAcknowledgement{inner: base.Unit, commit: true}}
	result, err = lost.Reserve(t.Context(), request("alex", "first"))
	if err != nil || result.Outcome != "replayed" || result.Available == nil || *result.Available != 7 {
		t.Fatalf("lost acknowledgement did not reconcile from the receipt: %+v %v", result, err)
	}
	state, counts := databaseSnapshot(t, db)
	if state[0].Version != 1 || counts != [3]int{1, 1, 1} {
		t.Fatalf("uncertain commit reran the command: %+v %v", state, counts)
	}
}
