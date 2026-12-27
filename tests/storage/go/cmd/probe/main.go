// Command probe runs the common fixture against its isolated PostgreSQL harness.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/techsavvyash/groot/runtimes/go/storage"
	"github.com/techsavvyash/groot/tests/storage/go/inventory"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	connect, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	db, err := inventory.OpenIsolated(connect, os.Getenv("GROOT_TEST_POSTGRES"))
	cancel()
	if err != nil {
		return err
	}
	defer db.Close()
	service := inventory.Postgres(db)
	input, output := bufio.NewScanner(os.Stdin), json.NewEncoder(os.Stdout)
	for input.Scan() {
		var request struct {
			inventory.Case
			Schedule *struct {
				ID    string
				After time.Time
			} `json:"schedule"`
			Claim      bool                `json:"claim"`
			CanReserve bool                `json:"canReserve"`
			Query      *inventory.Criteria `json:"query"`
		}
		if err := json.Unmarshal(input.Bytes(), &request); err != nil {
			return fmt.Errorf("invalid storage probe input")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var result any
		if job := request.Schedule; job != nil {
			unit := storage.NewSQL(db, sql.TxOptions{}, func(tx *sql.Tx) *sql.Tx { return tx })
			err = unit.With(ctx, func(ctx context.Context, tx *sql.Tx) error {
				event := storage.Event{ID: job.ID, Workspace: "north", Type: "reminder", Version: 1, Payload: []byte("{}")}
				return storage.Enqueue(ctx, tx, event, storage.EnqueueOptions{DeliverAfter: job.After})
			})
			result = job.ID
		} else if request.Claim {
			var leases []storage.Lease
			leases, err = storage.NewOutbox(db).Claim(ctx, 10, 30*time.Second)
			ids := []string{}
			for _, lease := range leases {
				ids = append(ids, lease.Event.ID)
			}
			result = ids
		} else if request.Query != nil {
			result = inventory.PresentRead(inventory.Read(ctx, inventory.PostgresReader{DB: db}, inventory.ReadRequest{
				Workspace: request.Workspace, Actor: request.Actor, Authorized: request.Authorized,
				CanReserve: request.CanReserve, Query: *request.Query,
			}))
		} else {
			result, _ = service.Reserve(ctx, request.Case)
		}
		cancel()
		if err != nil {
			return err
		}
		if err := output.Encode(result); err != nil {
			return fmt.Errorf("write storage probe response")
		}
	}
	return input.Err()
}
