// Package storage provides transaction boundaries for service-owned ports.
package storage

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
)

// UnitOfWork runs a callback at most once and commits only when it succeeds.
type UnitOfWork[Ports any] interface {
	With(context.Context, func(context.Context, Ports) error) error
}

// Within returns the callback's output only after a confirmed commit.
func Within[Ports, Result any](ctx context.Context, unit UnitOfWork[Ports], execute func(context.Context, Ports) (Result, error)) (Result, error) {
	var result Result
	err := unit.With(ctx, func(ctx context.Context, ports Ports) error {
		value, err := execute(ctx, ports)
		if err == nil {
			result = value
		}
		return err
	})
	if err != nil {
		var zero Result
		return zero, err
	}
	return result, nil
}

// ErrCommitUnknown means the caller must reconcile using durable state before
// attempting the same business operation again.
var ErrCommitUnknown = errors.New("transaction commit outcome is unknown")

type commitError struct{ cause error }

func (e commitError) Error() string   { return ErrCommitUnknown.Error() }
func (e commitError) Unwrap() []error { return []error{ErrCommitUnknown, e.cause} }

// SQL binds a real database/sql transaction to application-owned narrow ports.
// Callbacks must not keep a bound port after the transaction returns.
type SQL[Ports any] struct {
	db      *sql.DB
	bind    func(*sql.Tx) Ports
	options sql.TxOptions
}

func NewSQL[Ports any](db *sql.DB, options sql.TxOptions, bind func(*sql.Tx) Ports) *SQL[Ports] {
	return &SQL[Ports]{db: db, options: options, bind: bind}
}

func (u *SQL[Ports]) With(ctx context.Context, execute func(context.Context, Ports) error) error {
	tx, err := u.db.BeginTx(ctx, &u.options)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := execute(ctx, u.bind(tx)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return commitError{cause: err}
	}
	return nil
}

// Memory owns a clone-on-write state with immutable snapshots. The clone
// function must copy any mutable fields owned by the state.
type Memory[State any] struct {
	clone func(State) State
	gate  chan struct{}
	head  atomic.Pointer[State]
}

func NewMemory[State any](initial State, clone func(State) State) *Memory[State] {
	memory := &Memory[State]{clone: clone, gate: make(chan struct{}, 1)}
	state := clone(initial)
	memory.head.Store(&state)
	return memory
}

func (m *Memory[State]) Snapshot() State {
	return m.clone(*m.head.Load())
}

func (m *Memory[State]) With(ctx context.Context, execute func(context.Context, *State) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case m.gate <- struct{}{}:
	}
	defer func() { <-m.gate }()
	if err := ctx.Err(); err != nil {
		return err
	}
	state := m.Snapshot()
	if err := execute(ctx, &state); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	committed := m.clone(state)
	if err := ctx.Err(); err != nil {
		return err
	}
	m.head.Store(&committed)
	return nil
}

// BindMemory exposes narrow application ports instead of the memory state.
func BindMemory[State, Ports any](m *Memory[State], bind func(*State) Ports) UnitOfWork[Ports] {
	return memoryPorts[State, Ports]{memory: m, bind: bind}
}

type memoryPorts[State, Ports any] struct {
	memory *Memory[State]
	bind   func(*State) Ports
}

func (u memoryPorts[State, Ports]) With(ctx context.Context, execute func(context.Context, Ports) error) error {
	return u.memory.With(ctx, func(ctx context.Context, draft *State) error {
		return execute(ctx, u.bind(draft))
	})
}
