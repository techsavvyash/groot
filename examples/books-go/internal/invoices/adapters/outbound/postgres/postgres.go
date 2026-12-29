package adapter

import (
	"context"
	"database/sql"
	"errors"
	"time"

	outbound "example.com/books-go/internal/invoices/ports/outbound"
	_ "github.com/jackc/pgx/v5/stdlib"
	c "github.com/techsavvyash/groot/runtimes/go/config"
)

var _ outbound.PlanStore = (*Postgres)(nil)

var DSN = c.Secret("postgres.dsn", c.Required())
var Config = c.Group("invoices", DSN)

type Postgres struct{ db *sql.DB }

func NewPostgres(snapshot c.Snapshot) (*Postgres, func(), error) {
	url := DSN.Get(snapshot)
	if url == "" {
		return nil, nil, errors.New("configured PostgreSQL credential is missing")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		return nil, nil, errors.New("invalid PostgreSQL connection configuration")
	}
	db.SetMaxOpenConns(8)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, nil, errors.New("configured PostgreSQL is unavailable")
	}
	rows, err := db.QueryContext(ctx, "SELECT payments FROM invoices_payment_plans WHERE false")
	if err != nil {
		_ = db.Close()
		return nil, nil, errors.New("apply the adapter's database migration before startup")
	}
	_ = rows.Close()
	return &Postgres{db: db}, func() { _ = db.Close() }, nil
}

func (p *Postgres) Counts(ctx context.Context) ([]int64, error) {
	rows, err := p.db.QueryContext(ctx, "SELECT payments FROM invoices_payment_plans ORDER BY payments")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := []int64{}
	for rows.Next() {
		var count int64
		if err := rows.Scan(&count); err != nil {
			return nil, err
		}
		if count < 1 || count > 120 || len(counts) > 0 && counts[len(counts)-1] >= count {
			return nil, errors.New("invalid payment plan data")
		}
		counts = append(counts, count)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}
