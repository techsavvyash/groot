package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ReadScope captures the already-authorized visibility of a single read.
// Visibility must distinguish callers who can see different results. Filter
// is the canonical identity of typed filters and ordering. Version advances
// when a committed change invalidates the corresponding result set.
type ReadScope struct {
	Workspace  string
	Visibility string
	Query      string
	Filter     string
	Version    string
}

func (scope ReadScope) valid() bool {
	return scope.Workspace != "" && scope.Visibility != "" && scope.Query != "" && scope.Version != ""
}

func (scope ReadScope) key() string {
	encoded, _ := json.Marshal(scope)
	digest := sha256.Sum256(encoded)
	return "groot:read:v1:" + hex.EncodeToString(digest[:])
}

// Cache stores read-adapter values for a bounded lifetime. Implementations
// must honor context cancellation and return independent values if mutable.
type Cache[T any] interface {
	Get(context.Context, string) (T, bool, error)
	Put(context.Context, string, T, time.Duration) error
}

// ReadOptions defaults to bypassing the cache when TTL is zero. Use Bypass
// for sensitive reads and queries that require immediate consistency.
type ReadOptions struct {
	TTL     time.Duration
	Timeout time.Duration
	Bypass  bool
}

// ReadThrough uses the backing read on cache misses and cache failures.
// Scope is supplied only after authorization and includes all dimensions
// that affect the result (including page position when caching a page).
func ReadThrough[T any](ctx context.Context, cache Cache[T], scope ReadScope, options ReadOptions, read func(context.Context) (T, error)) (T, error) {
	if cache == nil || options.Bypass || options.TTL <= 0 || !scope.valid() {
		return read(ctx)
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = 50 * time.Millisecond
	}
	key := scope.key()
	lookup, cancel := context.WithTimeout(ctx, timeout)
	value, hit, err := cache.Get(lookup, key)
	cancel()
	if err == nil && hit && ctx.Err() == nil {
		return value, nil
	}
	value, err = read(ctx)
	if err == nil && ctx.Err() == nil {
		write, cancel := context.WithTimeout(ctx, timeout)
		_ = cache.Put(write, key, value, options.TTL)
		cancel()
	}
	return value, err
}

var ErrInvalidCursor = errors.New("invalid or expired read cursor")

const maxCursorPosition = 1024

// CursorCodec signs scoped pagination positions. Position remains visible in
// the token, so callers should use non-sensitive, deterministic sort keys.
type CursorCodec struct {
	key []byte
	ttl time.Duration
}

func NewCursorCodec(key []byte, ttl time.Duration) (*CursorCodec, error) {
	if len(key) < 32 || ttl <= 0 {
		return nil, errors.New("cursor requires a key of at least 32 bytes and a positive lifetime")
	}
	return &CursorCodec{key: append([]byte(nil), key...), ttl: ttl}, nil
}

type cursorPayload struct {
	Scope    string    `json:"s"`
	Position string    `json:"p"`
	Expires  time.Time `json:"e"`
}

var cursorEncoding = base64.RawURLEncoding.Strict()

// Encode signs a position for the current authorized scope and projection version.
func (codec *CursorCodec) Encode(scope ReadScope, position string) (string, error) {
	if !scope.valid() || position == "" || len(position) > maxCursorPosition {
		return "", ErrInvalidCursor
	}
	data, err := json.Marshal(cursorPayload{scope.key(), position, time.Now().Add(codec.ttl).UTC()})
	if err != nil {
		return "", ErrInvalidCursor
	}
	return cursorEncoding.EncodeToString(data) + "." + cursorEncoding.EncodeToString(codec.sign(data)), nil
}

// Decode returns the authenticated position after verifying the current scope
// and version. Callers must still authorize the query before calling Decode.
func (codec *CursorCodec) Decode(scope ReadScope, token string) (string, error) {
	if !scope.valid() || len(token) > 9000 {
		return "", ErrInvalidCursor
	}
	body, signature, ok := strings.Cut(token, ".")
	if !ok || len(signature) != cursorEncoding.EncodedLen(sha256.Size) {
		return "", ErrInvalidCursor
	}
	data, bodyErr := cursorEncoding.DecodeString(body)
	tag, tagErr := cursorEncoding.DecodeString(signature)
	if bodyErr != nil || tagErr != nil || !hmac.Equal(tag, codec.sign(data)) {
		return "", ErrInvalidCursor
	}
	var payload cursorPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Scope != scope.key() ||
		!time.Now().Before(payload.Expires) || payload.Position == "" || len(payload.Position) > maxCursorPosition {
		return "", ErrInvalidCursor
	}
	return payload.Position, nil
}

func (codec *CursorCodec) sign(data []byte) []byte {
	mac := hmac.New(sha256.New, codec.key)
	mac.Write([]byte("groot/cursor/v1:"))
	mac.Write(data)
	return mac.Sum(nil)
}
