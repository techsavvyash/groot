package inventory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/techsavvyash/groot/runtimes/go/storage"
)

func Postgres(db *sql.DB) Service {
	return Service{Unit: postgresUnit{storage.NewSQL[Transaction](db, sql.TxOptions{Isolation: sql.LevelReadCommitted},
		func(tx *sql.Tx) Transaction { return postgresTransaction{tx} })}}
}

type postgresUnit struct{ inner *storage.SQL[Transaction] }

func (p postgresUnit) With(ctx context.Context, fn func(context.Context, Transaction) error) error {
	err := p.inner.With(ctx, fn)
	if errors.Is(err, storage.ErrCommitUnknown) {
		return ErrUncertain
	}
	return err
}

// OpenIsolated opens only a harness-style private Unix socket. Production
// adapters own their own connection policy and do not use this fixture helper.
func OpenIsolated(ctx context.Context, dsn string) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid storage harness connection")
	}
	if dsn == "" || !filepath.IsAbs(cfg.Host) || cfg.User != "groot_test" || len(cfg.Fallbacks) > 0 {
		return nil, errors.New("storage tests require a private Unix-socket harness")
	}
	info, err := os.Stat(cfg.Host)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("storage harness socket directory is not private")
	}
	db := stdlib.OpenDB(*cfg)
	var isolated bool
	err = db.QueryRowContext(ctx, `SELECT inet_server_addr() IS NULL AND current_setting('listen_addresses') = ''`).Scan(&isolated)
	if err != nil || !isolated {
		_ = db.Close()
		return nil, errors.New("storage harness must have no network listener")
	}
	return db, nil
}

type postgresTransaction struct{ tx *sql.Tx }

func (p postgresTransaction) LockReceipt(ctx context.Context, key Scope) error {
	data, _ := json.Marshal([]string{"inventory-receipt-v1", key.Workspace, key.Actor, key.Operation, key.Key})
	sum := sha256.Sum256(data)
	lock := int64(binary.BigEndian.Uint64(sum[:8]))
	_, err := p.tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, lock)
	return err
}

func (p postgresTransaction) Receipt(ctx context.Context, key Scope) (Receipt, bool, error) {
	var receipt Receipt
	err := p.tx.QueryRowContext(ctx, `SELECT intent_hash,available,version,event_id FROM inventory_receipts
		WHERE workspace=$1 AND actor=$2 AND operation=$3 AND retry_key=$4`, key.Workspace, key.Actor, key.Operation, key.Key).
		Scan(&receipt.InputHash, &receipt.Available, &receipt.Version, &receipt.EventID)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	return receipt, err == nil, err
}

func (p postgresTransaction) Stock(ctx context.Context, workspace, sku string) (Stock, bool, error) {
	stock := Stock{Workspace: workspace, SKU: sku}
	err := p.tx.QueryRowContext(ctx, `SELECT available,version FROM inventory_stock WHERE workspace=$1 AND sku=$2`, workspace, sku).
		Scan(&stock.Available, &stock.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return Stock{}, false, nil
	}
	return stock, err == nil, err
}

func (p postgresTransaction) Update(ctx context.Context, prior Stock, units int64) (Stock, bool, error) {
	stock := Stock{Workspace: prior.Workspace, SKU: prior.SKU}
	err := p.tx.QueryRowContext(ctx, `UPDATE inventory_stock SET available=available-$4, version=version+1
		WHERE workspace=$1 AND sku=$2 AND version=$3 AND available >= $4 RETURNING available,version`,
		prior.Workspace, prior.SKU, prior.Version, units).Scan(&stock.Available, &stock.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return Stock{}, false, nil
	}
	return stock, err == nil, err
}

func (p postgresTransaction) AppendReceipt(ctx context.Context, key Scope, receipt Receipt) error {
	_, err := p.tx.ExecContext(ctx, `INSERT INTO inventory_receipts(workspace,actor,operation,retry_key,intent_hash,available,version,event_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, key.Workspace, key.Actor, key.Operation, key.Key, receipt.InputHash, receipt.Available, receipt.Version, receipt.EventID)
	return err
}

func (p postgresTransaction) AppendAudit(ctx context.Context, audit Audit) error {
	_, err := p.tx.ExecContext(ctx, `INSERT INTO inventory_audit(event_id,workspace,actor,operation,retry_key,sku,units,version)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, audit.EventID, audit.Scope.Workspace, audit.Scope.Actor, audit.Scope.Operation, audit.Scope.Key, audit.SKU, audit.Units, audit.Version)
	return err
}

func (p postgresTransaction) AppendEvent(ctx context.Context, event Event) error {
	_, err := p.tx.ExecContext(ctx, `INSERT INTO groot_outbox(event_id,workspace,event_type,event_version,payload)
		VALUES ($1,$2,$3,$4,$5::jsonb)`, event.ID, event.Workspace, event.Type, event.Schema, event.Payload)
	return err
}
