package memory

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestCountsAreIndependent(t *testing.T) {
	store := NewMemory()
	for range 2 {
		counts, err := store.Counts(t.Context())
		if err != nil || !slices.Equal(counts, []int64{1, 3}) {
			t.Fatalf("got %v, %v", counts, err)
		}
		counts[0] = 99
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.Counts(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
