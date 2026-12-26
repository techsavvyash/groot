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
		var request inventory.Case
		if err := json.Unmarshal(input.Bytes(), &request); err != nil {
			return fmt.Errorf("invalid storage probe input")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		result, _ := service.Reserve(ctx, request)
		cancel()
		if err := output.Encode(result); err != nil {
			return fmt.Errorf("write storage probe response")
		}
	}
	return input.Err()
}
