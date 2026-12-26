// Command probe runs the common fixture against its isolated PostgreSQL harness.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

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
			CanReserve bool                `json:"canReserve"`
			Query      *inventory.Criteria `json:"query"`
		}
		if err := json.Unmarshal(input.Bytes(), &request); err != nil {
			return fmt.Errorf("invalid storage probe input")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var result any
		if request.Query != nil {
			result = inventory.PresentRead(inventory.Read(ctx, inventory.PostgresReader{DB: db}, inventory.ReadRequest{
				Workspace: request.Workspace, Actor: request.Actor, Authorized: request.Authorized,
				CanReserve: request.CanReserve, Query: *request.Query,
			}))
		} else {
			result, _ = service.Reserve(ctx, request.Case)
		}
		cancel()
		if err := output.Encode(result); err != nil {
			return fmt.Errorf("write storage probe response")
		}
	}
	return input.Err()
}
