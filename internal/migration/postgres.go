package migration

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const ledger = "groot_schema_migrations"

type Entry struct {
	ID      string `json:"id"`
	SHA256  string `json:"sha256"`
	Ordinal int64  `json:"ordinal"`
}

type Status struct {
	Version int         `json:"version"`
	Project string      `json:"project"`
	Schema  string      `json:"schema"`
	PlanID  string      `json:"planId"`
	Applied []Entry     `json:"applied"`
	Pending []Migration `json:"pending"`
}

type ApplyOptions struct {
	Expected         string
	AllowDestructive bool
}

func PostgreSQL(ctx context.Context, plan Plan, dsn string, apply bool, options ApplyOptions) (Status, error) {
	status := Status{Version: 1, Project: plan.Project, PlanID: plan.ID, Applied: []Entry{}, Pending: []Migration{}}
	if dsn == "" {
		return status, errors.New("set GROOT_MIGRATION_DSN for PostgreSQL migration commands")
	}
	if options.Expected != "" && options.Expected != plan.ID {
		return status, errors.New("migration plan differs from --expect")
	}
	settings, err := pgx.ParseConfig(dsn)
	if err != nil {
		return status, errors.New("invalid PostgreSQL migration connection settings")
	}
	settings.OnNotice = func(*pgconn.PgConn, *pgconn.Notice) {}
	conn, err := pgx.ConnectConfig(ctx, settings)
	if err != nil {
		return status, errors.New("could not connect to the PostgreSQL migration database")
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	policy := pgx.TxOptions{AccessMode: pgx.ReadOnly}
	if apply {
		policy.AccessMode = pgx.ReadWrite
	}
	tx, err := conn.BeginTx(ctx, policy)
	if err != nil {
		return status, postgresError("begin migration transaction", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()
	schema := plan.Schema
	if schema == "" {
		if err := tx.QueryRow(ctx, "SELECT COALESCE(current_schema(), '')").Scan(&schema); err != nil {
			return status, postgresError("identify the migration schema", err)
		}
	}
	if !allowedSchema(schema) {
		return status, errors.New("invalid target PostgreSQL migration schema")
	}
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname = $1)", schema).Scan(&exists); err != nil {
		return status, postgresError("verify migration schema", err)
	}
	if !exists {
		return status, errors.New("target PostgreSQL migration schema does not exist")
	}
	status.Schema = schema
	if _, err := tx.Exec(ctx, "SELECT pg_catalog.set_config('search_path', $1, true)", pgx.Identifier{schema}.Sanitize()+", pg_catalog"); err != nil {
		return status, postgresError("configure the migration transaction schema", err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL standard_conforming_strings = on"); err != nil {
		return status, postgresError("configure migration SQL quoting", err)
	}
	lock := "pg_advisory_xact_lock_shared"
	if apply {
		lock = "pg_advisory_xact_lock"
	}
	if _, err := tx.Exec(ctx, "SELECT pg_catalog."+lock+"(pg_catalog.hashtextextended(current_database() || ':' || $1 || ':groot.migrations', 0))", schema); err != nil {
		return status, postgresError("acquire the migration lock", err)
	}
	table := pgx.Identifier{schema, ledger}.Sanitize()
	records, err := readLedger(ctx, tx, table, plan.Project)
	if err != nil {
		return status, err
	}
	pending, err := validateHistory(plan.Migrations, records)
	if err != nil {
		return status, err
	}
	status.Applied, status.Pending = records, pending
	if !apply || len(pending) == 0 {
		return status, nil
	}
	for _, migration := range pending {
		if migration.Destructive && (!options.AllowDestructive || options.Expected == "") {
			return status, fmt.Errorf("migration %s requires explicit review. Apply it with --allow-destructive and --expect", migration.ID)
		}
	}
	ddl := " (project text NOT NULL, id text NOT NULL, checksum text NOT NULL CHECK (length(checksum) = 64)," +
		" ordinal bigint NOT NULL CHECK (ordinal > 0), applied_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP," +
		" PRIMARY KEY (project,id), UNIQUE (project,ordinal))"
	if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+table+ddl); err != nil {
		return status, postgresError("prepare migration history", err)
	}
	next := int64(len(records))
	for _, migration := range pending {
		if _, err := tx.Exec(ctx, migration.sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			return status, postgresError("apply migration "+migration.ID, err)
		}
		next++
		if _, err := tx.Exec(ctx, "INSERT INTO "+table+" (project,id,checksum,ordinal) VALUES ($1,$2,$3,$4)", plan.Project, migration.ID, migration.SHA256, next); err != nil {
			return status, postgresError("record migration "+migration.ID, err)
		}
	}
	confirmed, err := readLedger(ctx, tx, table, plan.Project)
	if err != nil {
		return status, err
	}
	if outstanding, err := validateHistory(plan.Migrations, confirmed); err != nil || len(outstanding) > 0 {
		return status, errors.New("migration execution changed the migration history unexpectedly")
	}
	if err := tx.Commit(ctx); err != nil {
		return status, errors.New("migration commit outcome is unknown. Run migration status before retrying")
	}
	status.Applied = confirmed
	status.Pending = []Migration{}
	return status, nil
}

func readLedger(ctx context.Context, tx pgx.Tx, table, project string) ([]Entry, error) {
	var present bool
	if err := tx.QueryRow(ctx, "SELECT pg_catalog.to_regclass($1) IS NOT NULL", table).Scan(&present); err != nil {
		return nil, postgresError("locate migration history", err)
	}
	result := []Entry{}
	if !present {
		return result, nil
	}
	rows, err := tx.Query(ctx, "SELECT id, checksum, ordinal FROM "+table+" WHERE project=$1 ORDER BY ordinal", project)
	if err != nil {
		return nil, postgresError("read migration history", err)
	}
	defer rows.Close()
	for rows.Next() {
		var record Entry
		if err := rows.Scan(&record.ID, &record.SHA256, &record.Ordinal); err != nil {
			return nil, postgresError("read migration history row", err)
		}
		result = append(result, record)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("read migration history", err)
	}
	return result, nil
}

func validateHistory(planned []Migration, history []Entry) ([]Migration, error) {
	pending := []Migration{}
	local := map[string]Migration{}
	applied := map[string]bool{}
	latest := map[string]uint64{}
	for _, item := range planned {
		local[item.ID] = item
	}
	for index, entry := range history {
		migration, ok := local[entry.ID]
		if !ok {
			return nil, errors.New("migration history contains an applied ID missing from source")
		}
		if applied[entry.ID] || entry.Ordinal != int64(index+1) || migration.number <= latest[migration.stream] {
			return nil, errors.New("migration history is duplicate or out of order")
		}
		if entry.SHA256 != migration.SHA256 {
			return nil, fmt.Errorf("applied migration checksum differs: %s", migration.ID)
		}
		applied[entry.ID] = true
		latest[migration.stream] = migration.number
	}
	for _, migration := range planned {
		if applied[migration.ID] {
			continue
		}
		if migration.number <= latest[migration.stream] {
			return nil, fmt.Errorf("migration %s sorts before applied history in its directory. Give the unapplied file a later numeric prefix", migration.ID)
		}
		pending = append(pending, migration)
	}
	return pending, nil
}

var sqlState = regexp.MustCompile(`^[A-Z0-9]{5}$`)

func postgresError(action string, err error) error {
	var failure *pgconn.PgError
	if errors.As(err, &failure) && sqlState.MatchString(failure.Code) {
		return fmt.Errorf("%s (PostgreSQL SQLSTATE %s)", action, failure.Code)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s canceled", action)
	}
	return errors.New(action + " failed")
}
