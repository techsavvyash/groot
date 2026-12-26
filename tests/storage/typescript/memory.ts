import * as Effect from "effect/Effect"
import * as Semaphore from "effect/Semaphore"
import type { Audit, Event, Key, Ports, Receipt, Stock, Unit } from "./command.ts"

const identity = (parts: readonly string[]) => JSON.stringify(parts)

export function memory(seed: readonly Stock[], beforeEvent: () => Effect.Effect<void, unknown> = () => Effect.void) {
  let stocks = new Map(seed.map(stock => [identity([stock.workspace, stock.sku]), { ...stock }]))
  let receipts = new Map<string, Receipt>()
  let audit: Audit[] = []
  let events: Event[] = []
  const lock = Semaphore.makeUnsafe(1)

  const unit: Unit = {
    with: work => lock.withPermit(Effect.suspend(() => {
      const nextStocks = new Map(stocks)
      const nextReceipts = new Map(receipts)
      const nextAudit = [...audit]
      const nextEvents = [...events]
      const ports: Ports = {
        lock: () => Effect.void,
        receipt: (key: Key) => Effect.sync(() => nextReceipts.get(identity(key))),
        stock: (workspace, sku) => Effect.sync(() => nextStocks.get(identity([workspace, sku]))),
        update: (prior, units) => Effect.sync(() => {
          const id = identity([prior.workspace, prior.sku])
          const current = nextStocks.get(id)
          if (current?.version !== prior.version || current.available < units) return undefined
          const updated = { ...current, version: current.version + 1, available: current.available - units }
          nextStocks.set(id, updated)
          return updated
        }),
        appendReceipt: (key, receipt) => Effect.sync(() => { nextReceipts.set(identity(key), receipt) }),
        appendAudit: record => Effect.sync(() => { nextAudit.push(record) }),
        appendEvent: event => Effect.andThen(beforeEvent(), Effect.sync(() => { nextEvents.push(event) })),
      }
      return Effect.tap(work(ports), () => Effect.sync(() => {
        stocks = nextStocks
        receipts = nextReceipts
        audit = nextAudit
        events = nextEvents
      }))
    })),
  }
  return { unit, read: () => ({ stock: [...stocks.values()], receipts: receipts.size, audit: [...audit], events: [...events] }) }
}
