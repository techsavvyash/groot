// Package inventory is a service-owned fixture for storage conformance.
package inventory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"regexp"
)

const Operation = "inventory.reserve.v1"

type Intent struct {
	Key     string `json:"key"`
	SKU     string `json:"sku"`
	Units   int64  `json:"units"`
	Version int64  `json:"version"`
}

// Case receives the trusted policy output separately from client intent.
type Case struct {
	Actor      string `json:"actor"`
	Workspace  string `json:"workspace"`
	Authorized bool   `json:"authorized"`
	Intent     Intent `json:"intent"`
}

type Result struct {
	Outcome   string `json:"outcome"`
	Available *int64 `json:"available,omitempty"`
	Version   *int64 `json:"version,omitempty"`
}

type Stock struct {
	Workspace string `json:"workspace"`
	SKU       string `json:"sku"`
	Available int64  `json:"available"`
	Version   int64  `json:"version"`
}

type Scope struct{ Workspace, Actor, Operation, Key string }

type Receipt struct {
	InputHash          string
	Available, Version int64
	EventID            string
}

type Audit struct {
	EventID        string
	Scope          Scope
	SKU            string
	Units, Version int64
}

type Event struct {
	ID, Workspace, Type string
	Schema              int
	Payload             []byte
}

type EventPayload struct {
	SKU       string `json:"sku"`
	Units     int64  `json:"units"`
	Available int64  `json:"available"`
	Version   int64  `json:"version"`
}

// Transaction contains only the ports needed by this application command.
type Transaction interface {
	LockReceipt(context.Context, Scope) error
	Receipt(context.Context, Scope) (Receipt, bool, error)
	Stock(context.Context, string, string) (Stock, bool, error)
	Update(context.Context, Stock, int64) (Stock, bool, error)
	AppendReceipt(context.Context, Scope, Receipt) error
	AppendAudit(context.Context, Audit) error
	AppendEvent(context.Context, Event) error
}

type UnitOfWork interface {
	With(context.Context, func(context.Context, Transaction) error) error
}

type Service struct{ Unit UnitOfWork }

var ErrUncertain = errors.New("inventory command commit outcome is uncertain")

func within[T any](ctx context.Context, unit UnitOfWork, work func(context.Context, Transaction) (T, error)) (T, error) {
	var result T
	err := unit.With(ctx, func(ctx context.Context, tx Transaction) error {
		value, err := work(ctx, tx)
		if err == nil {
			result = value
		}
		return err
	})
	if err != nil {
		var empty T
		return empty, err
	}
	return result, nil
}

type outcome string

func (o outcome) Error() string { return string(o) }

const (
	conflict     outcome = "key_conflict"
	stale        outcome = "version_conflict"
	missing      outcome = "not_found"
	insufficient outcome = "insufficient_stock"
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,160}$`)

func (service Service) Reserve(ctx context.Context, request Case) (Result, error) {
	if !request.Authorized {
		return Result{Outcome: "forbidden"}, nil
	}
	command := request.Intent
	if !identifier.MatchString(request.Actor) || !identifier.MatchString(request.Workspace) ||
		!identifier.MatchString(command.Key) || !identifier.MatchString(command.SKU) ||
		command.Units <= 0 || command.Units > math.MaxInt32 || command.Version < 0 || command.Version == math.MaxInt64 {
		return Result{Outcome: "invalid"}, nil
	}
	scope := Scope{Workspace: request.Workspace, Actor: request.Actor, Operation: Operation, Key: command.Key}
	hash := digest(Operation, command.SKU, command.Units, command.Version)
	result, err := within(ctx, service.Unit, func(ctx context.Context, tx Transaction) (Result, error) {
		if err := tx.LockReceipt(ctx, scope); err != nil {
			return Result{}, err
		}
		previous, found, err := tx.Receipt(ctx, scope)
		if err != nil {
			return Result{}, err
		}
		if found {
			if previous.InputHash != hash {
				return Result{}, conflict
			}
			return receiptResult("replayed", previous), nil
		}
		current, found, err := tx.Stock(ctx, scope.Workspace, command.SKU)
		if err != nil {
			return Result{}, err
		}
		if !found {
			return Result{}, missing
		}
		if current.Version != command.Version {
			return Result{}, stale
		}
		if current.Available < command.Units {
			return Result{}, insufficient
		}
		next, updated, err := tx.Update(ctx, current, command.Units)
		if err != nil {
			return Result{}, err
		}
		if !updated {
			return Result{}, stale
		}
		id := "inventory." + digest(scope.Workspace, scope.Actor, scope.Operation, scope.Key)
		payload, err := json.Marshal(EventPayload{SKU: command.SKU, Units: command.Units, Available: next.Available, Version: next.Version})
		if err != nil {
			return Result{}, err
		}
		event := Event{ID: id, Workspace: scope.Workspace, Type: "inventory.reserved", Schema: 1, Payload: payload}
		if err := tx.AppendEvent(ctx, event); err != nil {
			return Result{}, err
		}
		audit := Audit{EventID: id, Scope: scope, SKU: command.SKU, Units: command.Units, Version: next.Version}
		if err := tx.AppendAudit(ctx, audit); err != nil {
			return Result{}, err
		}
		receipt := Receipt{InputHash: hash, Available: next.Available, Version: next.Version, EventID: id}
		if err := tx.AppendReceipt(ctx, scope, receipt); err != nil {
			return Result{}, err
		}
		return receiptResult("committed", receipt), nil
	})
	if err == nil {
		return result, nil
	}
	var failure outcome
	if errors.As(err, &failure) {
		return Result{Outcome: string(failure)}, nil
	}
	if errors.Is(err, ErrUncertain) {
		return service.reconcile(ctx, scope, hash)
	}
	return Result{Outcome: "unavailable"}, err
}

func (service Service) reconcile(ctx context.Context, scope Scope, hash string) (Result, error) {
	result, err := within(ctx, service.Unit, func(ctx context.Context, tx Transaction) (Result, error) {
		if err := tx.LockReceipt(ctx, scope); err != nil {
			return Result{}, err
		}
		receipt, found, err := tx.Receipt(ctx, scope)
		if err != nil {
			return Result{}, err
		}
		if !found {
			return Result{}, ErrUncertain
		}
		if receipt.InputHash != hash {
			return Result{}, conflict
		}
		return receiptResult("replayed", receipt), nil
	})
	if err != nil {
		if errors.Is(err, conflict) {
			return Result{Outcome: "key_conflict"}, nil
		}
		return Result{Outcome: "uncertain"}, ErrUncertain
	}
	return result, nil
}

func digest(items ...any) string {
	// The caller supplies only JSON strings and bounded integers.
	canonical, _ := json.Marshal(items)
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

func receiptResult(name string, receipt Receipt) Result {
	return Result{Outcome: name, Available: &receipt.Available, Version: &receipt.Version}
}
