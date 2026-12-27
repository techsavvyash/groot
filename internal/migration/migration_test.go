package migration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestMigrationPlanIsOfflineAndUsesNativeFolders(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	writeMigration(t, root, "migrations/007_last.sql", "CREATE TABLE ordered (id bigint); -- private-canary")
	writeMigration(t, root, "internal/shop/adapters/outbound/postgres/001_shop_entries.sql", "CREATE TABLE first (id bigint);")
	plan, err := Build(root, "shop", "go", "shop_test")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Migrations) != 2 || plan.Migrations[0].File != "internal/shop/adapters/outbound/postgres/001_shop_entries.sql" {
		t.Fatalf("unexpected migrations: %+v", plan.Migrations)
	}
	repeat, err := Build(root, "shop", "go", "shop_test")
	if err != nil || repeat.ID != plan.ID {
		t.Fatalf("unstable plan: %v", err)
	}
	data, err := json.Marshal(plan)
	if err != nil || strings.Contains(string(data), "private-canary") {
		t.Fatalf("plan exposed SQL: %v", err)
	}
	if _, err := PostgreSQL(t.Context(), plan, "postgres://deploy:private-canary@127.0.0.1:1/groot?connect_timeout=1", false, ApplyOptions{}); err == nil || strings.Contains(err.Error(), "private-canary") {
		t.Fatalf("missing or unsafe PostgreSQL connection error: %v", err)
	}
}

func TestManagedSQLBoundaries(t *testing.T) {
	for _, item := range []struct {
		script          string
		review, invalid bool
	}{
		{"CREATE TABLE shop (id bigint); -- DROP ignored", false, false},
		{"CREATE TABLE shop (note text DEFAULT 'commit;'); /* drop /* nested */ comment */", false, false},
		{"CREATE TABLE shop (note text DEFAULT E'escaped\\'semicolon;');", false, false},
		{"CREATE TABLE shop (id bigint); COMMIT; DROP TABLE shop;", false, true},
		{"CREATE INDEX CONCURRENTLY sample ON shop(id);", false, true},
		{"CREATE TABLE shop (id bigint); ALTER TABLE shop ADD COLUMN note text, DROP COLUMN id;", true, false},
		{"ALTER TABLE shop ADD COLUMN note text, ALTER COLUMN id TYPE text;", true, false},
		{"ALTER TABLE shop ADD COLUMN note text, DISABLE TRIGGER ALL;", true, false},
		{"ALTER TABLE shop ADD COLUMN note text;", false, false},
		{"DO $$ BEGIN RAISE NOTICE 'quoted;commit'; END $$;", true, false},
		{"CREATE TABLE a (id bigint); /* unclosed", false, true},
	} {
		review, err := classifySQL(item.script)
		if (err != nil) != item.invalid || !item.invalid && review != item.review {
			t.Errorf("classification %q: review=%t, err=%v", item.script, review, err)
		}
	}
}

func TestPostgresMigrationsConcurrentImmutableAndAtomic(t *testing.T) {
	dsn := os.Getenv("GROOT_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("use the disposable PostgreSQL storage harness")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	connection, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("connect disposable PostgreSQL")
	}
	defer connection.Close(context.Background())
	if _, err := connection.Exec(ctx, "CREATE SCHEMA migration_shop; CREATE SCHEMA migration_failed"); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	writeMigration(t, root, "migrations/005_create.sql", "CREATE TABLE items (id bigint PRIMARY KEY); INSERT INTO items (id) VALUES (1), (3);")
	plan, err := Build(root, "shop", "go", "migration_shop")
	if err != nil {
		t.Fatal(err)
	}
	status, err := PostgreSQL(ctx, plan, dsn, false, ApplyOptions{})
	if err != nil || len(status.Pending) != 1 || len(status.Applied) != 0 {
		t.Fatalf("initial status: %+v, %v", status, err)
	}
	var ledgerExists bool
	if err := connection.QueryRow(ctx, "SELECT to_regclass('migration_shop.groot_schema_migrations') IS NOT NULL").Scan(&ledgerExists); err != nil || ledgerExists {
		t.Fatal("read-only status created a ledger")
	}
	blocker, err := connection.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	if _, err := blocker.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended(current_database() || ':migration_shop:groot.migrations',0))"); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	var started sync.WaitGroup
	for range 2 {
		started.Add(1)
		go func() {
			started.Done()
			_, err := PostgreSQL(ctx, plan, dsn, true, ApplyOptions{Expected: plan.ID})
			results <- err
		}()
	}
	started.Wait()
	select {
	case err := <-results:
		t.Fatalf("concurrent apply bypassed the lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	var seeded int
	if err := connection.QueryRow(ctx, "SELECT COUNT(*) FROM migration_shop.items WHERE id IN (1, 3)").Scan(&seeded); err != nil || seeded != 2 {
		t.Fatalf("seed rows after concurrent apply: %d (%v)", seeded, err)
	}
	status, err = PostgreSQL(ctx, plan, dsn, false, ApplyOptions{})
	if err != nil || len(status.Pending) != 0 || len(status.Applied) != 1 {
		t.Fatalf("committed status: %+v, %v", status, err)
	}

	writeMigration(t, root, "internal/shop/adapters/outbound/postgres/001_other.sql", "CREATE TABLE second_feature (id bigint);")
	expanded, err := Build(root, "shop", "go", "migration_shop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PostgreSQL(ctx, expanded, dsn, true, ApplyOptions{}); err != nil {
		t.Fatalf("new adapter stream: %v", err)
	}
	writeMigration(t, root, "migrations/002_inserted.sql", "CREATE TABLE bypass (id bigint);")
	inserted, err := Build(root, "shop", "go", "migration_shop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PostgreSQL(ctx, inserted, dsn, true, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "later numeric prefix") {
		t.Fatalf("history insertion accepted: %v", err)
	}
	if err := root.Remove("migrations/002_inserted.sql"); err != nil {
		t.Fatal(err)
	}
	writeMigration(t, root, "migrations/005_create.sql", "CREATE TABLE items (changed bigint);")
	drift, err := Build(root, "shop", "go", "migration_shop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PostgreSQL(ctx, drift, dsn, true, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "checksum differs") {
		t.Fatalf("history repair accepted: %v", err)
	}

	writeMigration(t, root, "migrations/006_fail.sql", "SELECT private_canary_no_such_function();")
	failed, err := Build(root, "shop", "go", "migration_failed")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PostgreSQL(ctx, failed, dsn, true, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "explicit review") {
		t.Fatalf("unreviewed SQL was accepted: %v", err)
	}
	if _, err := PostgreSQL(ctx, failed, dsn, true, ApplyOptions{Expected: failed.ID, AllowDestructive: true}); err == nil || strings.Contains(err.Error(), "private_canary") {
		t.Fatalf("invalid or unsafe apply error: %v", err)
	}
	var remnants bool
	if err := connection.QueryRow(ctx, "SELECT to_regclass('migration_failed.items') IS NOT NULL OR to_regclass('migration_failed.groot_schema_migrations') IS NOT NULL").Scan(&remnants); err != nil || remnants {
		t.Fatalf("failed migration left state: %v %v", remnants, err)
	}
}

func writeMigration(t *testing.T, root *os.Root, path, sql string) {
	t.Helper()
	if err := root.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(path, []byte(sql), 0644); err != nil {
		t.Fatal(err)
	}
}
