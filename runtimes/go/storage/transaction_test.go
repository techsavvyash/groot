package storage

import (
	"context"
	"errors"
	"maps"
	"testing"
)

func TestMemoryIsolationAndCommitBoundary(t *testing.T) {
	memory := NewMemory(map[string]int{"north": 10}, maps.Clone[map[string]int, string, int])
	ctx := t.Context()
	var retained *map[string]int
	value, err := Within(ctx, memory, func(_ context.Context, state *map[string]int) (int, error) {
		retained = state
		(*state)["north"] = 7
		if got := memory.Snapshot()["north"]; got != 10 {
			t.Fatalf("uncommitted value escaped: %d", got)
		}
		return 7, nil
	})
	if err != nil || value != 7 {
		t.Fatalf("commit result = %d %v", value, err)
	}
	(*retained)["north"] = 99
	copy := memory.Snapshot()
	copy["north"] = 42
	if got := memory.Snapshot()["north"]; got != 7 {
		t.Fatalf("mutable value escaped a memory transaction: %d", got)
	}
	rejected := errors.New("reject")
	value, err = Within(ctx, memory, func(_ context.Context, state *map[string]int) (int, error) {
		(*state)["north"] = 66
		return 66, rejected
	})
	if value != 0 || !errors.Is(err, rejected) {
		t.Fatalf("failed command escaped: %d %v", value, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	err = memory.With(canceled, func(_ context.Context, state *map[string]int) error {
		(*state)["north"] = 5
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || memory.Snapshot()["north"] != 7 {
		t.Fatal("canceled transaction committed")
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("memory transaction swallowed a panic")
			}
		}()
		_ = memory.With(ctx, func(_ context.Context, state *map[string]int) error {
			(*state)["north"] = 1
			panic("failure")
		})
	}()
	if memory.Snapshot()["north"] != 7 {
		t.Fatal("panicking transaction committed")
	}
}
