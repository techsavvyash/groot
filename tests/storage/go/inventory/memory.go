package inventory

import (
	"context"
	"maps"
	"slices"

	"github.com/techsavvyash/groot/runtimes/go/storage"
)

type stockKey struct{ workspace, sku string }
type MemoryState struct {
	stock    map[stockKey]Stock
	Receipts map[Scope]Receipt
	Audit    []Audit
	Events   []Event
}

func NewMemory(seed []Stock) (Service, *storage.Memory[MemoryState]) {
	initial := MemoryState{stock: make(map[stockKey]Stock), Receipts: make(map[Scope]Receipt)}
	for _, stock := range seed {
		initial.stock[stockKey{stock.Workspace, stock.SKU}] = stock
	}
	memory := storage.NewMemory(initial, func(state MemoryState) MemoryState {
		state.stock = maps.Clone(state.stock)
		state.Receipts = maps.Clone(state.Receipts)
		state.Audit = slices.Clone(state.Audit)
		state.Events = slices.Clone(state.Events)
		for index := range state.Events {
			state.Events[index].Payload = slices.Clone(state.Events[index].Payload)
		}
		return state
	})
	return Service{Unit: storage.BindMemory(memory, func(state *MemoryState) Transaction { return memoryTransaction{state} })}, memory
}

func (state MemoryState) Stock() []Stock {
	result := slices.Collect(maps.Values(state.stock))
	slices.SortFunc(result, func(a, b Stock) int {
		if a.Workspace != b.Workspace {
			if a.Workspace < b.Workspace {
				return -1
			}
			return 1
		}
		if a.SKU < b.SKU {
			return -1
		}
		if a.SKU > b.SKU {
			return 1
		}
		return 0
	})
	return result
}

type memoryTransaction struct{ state *MemoryState }

func (m memoryTransaction) LockReceipt(ctx context.Context, _ Scope) error { return ctx.Err() }
func (m memoryTransaction) Receipt(ctx context.Context, scope Scope) (Receipt, bool, error) {
	receipt, found := m.state.Receipts[scope]
	return receipt, found, ctx.Err()
}
func (m memoryTransaction) Stock(ctx context.Context, workspace, sku string) (Stock, bool, error) {
	stock, found := m.state.stock[stockKey{workspace, sku}]
	return stock, found, ctx.Err()
}
func (m memoryTransaction) Update(ctx context.Context, prior Stock, units int64) (Stock, bool, error) {
	if err := ctx.Err(); err != nil {
		return Stock{}, false, err
	}
	key := stockKey{prior.Workspace, prior.SKU}
	current, found := m.state.stock[key]
	if !found || current.Version != prior.Version || current.Available < units {
		return Stock{}, false, nil
	}
	current.Available -= units
	current.Version++
	m.state.stock[key] = current
	return current, true, nil
}
func (m memoryTransaction) AppendReceipt(ctx context.Context, scope Scope, receipt Receipt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, found := m.state.Receipts[scope]; found {
		return conflict
	}
	m.state.Receipts[scope] = receipt
	return nil
}
func (m memoryTransaction) AppendAudit(ctx context.Context, audit Audit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.state.Audit = append(m.state.Audit, audit)
	return nil
}
func (m memoryTransaction) AppendEvent(ctx context.Context, event Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.state.Events = append(m.state.Events, event)
	return nil
}
