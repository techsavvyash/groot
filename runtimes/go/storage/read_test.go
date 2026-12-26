package storage

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestCursorBoundToAuthorizedScopeAndProjectionVersion(t *testing.T) {
	key := bytes.Repeat([]byte{13}, 32)
	codec, err := NewCursorCodec(key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	scope := ReadScope{"north", "member", "inventory", "status=available", "12"}
	token, err := codec.Encode(scope, "last-sku")
	if err != nil {
		t.Fatal(err)
	}
	key[0] = 0
	if got, err := codec.Decode(scope, token); err != nil || got != "last-sku" {
		t.Fatalf("position = %q, %v", got, err)
	}
	for _, foreign := range []ReadScope{
		{"south", "member", "inventory", "status=available", "12"},
		{"north", "manager", "inventory", "status=available", "12"},
		{"north", "member", "orders", "status=available", "12"},
		{"north", "member", "inventory", "status=all", "12"},
		{"north", "member", "inventory", "status=available", "13"},
	} {
		if _, err := codec.Decode(foreign, token); !errors.Is(err, ErrInvalidCursor) {
			t.Fatalf("foreign cursor succeeded for %+v: %v", foreign, err)
		}
	}
	if _, err := codec.Decode(scope, "a"+token[1:]); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("tampered cursor accepted: %v", err)
	}
	expiring, err := NewCursorCodec(key, time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	expired, err := expiring.Encode(scope, "last-sku")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := expiring.Decode(scope, expired); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("expired cursor accepted: %v", err)
	}
}

type testReadCache struct {
	values map[string]int
	err    error
	ttl    time.Duration
}

func (cache *testReadCache) Get(_ context.Context, key string) (int, bool, error) {
	value, found := cache.values[key]
	return value, found, cache.err
}

func (cache *testReadCache) Put(_ context.Context, key string, value int, ttl time.Duration) error {
	if cache.err != nil {
		return cache.err
	}
	cache.values[key] = value
	cache.ttl = ttl
	return nil
}

func TestReadThroughIsolationBypassAndOutage(t *testing.T) {
	scope := ReadScope{"north", "member", "inventory", "status=available", "12"}
	options := ReadOptions{TTL: time.Minute}
	cache := &testReadCache{values: make(map[string]int)}
	reads := 0
	read := func(context.Context) (int, error) {
		reads++
		return reads, nil
	}
	expect := func(scope ReadScope, options ReadOptions, want int) {
		t.Helper()
		if got, err := ReadThrough(t.Context(), cache, scope, options, read); err != nil || got != want {
			t.Fatalf("read result = %d, %v; want %d", got, err, want)
		}
	}
	expect(scope, options, 1)
	expect(scope, options, 1)
	if cache.ttl != options.TTL {
		t.Fatalf("cache expiry = %v; want %v", cache.ttl, options.TTL)
	}
	other := scope
	other.Workspace = "south"
	expect(other, options, 2)
	other = scope
	other.Filter = ""
	expect(other, options, 3)
	other = scope
	other.Visibility = "manager"
	expect(other, options, 4)
	other = scope
	other.Version = "13"
	expect(other, options, 5)
	expect(scope, ReadOptions{TTL: time.Minute, Bypass: true}, 6)
	expect(scope, ReadOptions{}, 7)
	cache.err = errors.New("cache unavailable")
	expect(scope, options, 8)
	cache.err = nil
	expect(scope, options, 1)
}
