import { createHash } from "node:crypto"
import * as Effect from "effect/Effect"

export const operation = "inventory.reserve.v1"
export interface Case {
  actor: string
  workspace: string
  authorized: boolean
  intent: { key: string; sku: string; units: number; version: number }
}
export interface Outcome { outcome: string; available?: number; version?: number }
export interface Stock { workspace: string; sku: string; available: number; version: number }
export interface Receipt { hash: string; available: number; version: number; eventId: string }
export type Key = readonly [workspace: string, actor: string, operation: string, key: string]
export interface Audit { eventId: string; key: Key; sku: string; units: number; version: number }
export interface Event { id: string; workspace: string; type: string; version: number; payload: object }

export interface Ports {
  lock(key: Key): Effect.Effect<void, unknown>
  receipt(key: Key): Effect.Effect<Receipt | undefined, unknown>
  stock(workspace: string, sku: string): Effect.Effect<Stock | undefined, unknown>
  update(stock: Stock, units: number): Effect.Effect<Stock | undefined, unknown>
  appendReceipt(key: Key, receipt: Receipt): Effect.Effect<void, unknown>
  appendAudit(audit: Audit): Effect.Effect<void, unknown>
  appendEvent(event: Event): Effect.Effect<void, unknown>
}
export interface Unit { with<A>(work: (ports: Ports) => Effect.Effect<A, unknown>): Effect.Effect<A, unknown> }
export class Uncertain extends Error {}
class Rejection {
  readonly outcome: string
  constructor(outcome: string) { this.outcome = outcome }
}

export function digest(items: readonly unknown[]) {
  return createHash("sha256").update(JSON.stringify(items)).digest("hex")
}
const identifier = /^[A-Za-z0-9_.-]{1,160}$/
const result = (outcome: string, { available, version }: Receipt): Outcome => ({ outcome, available, version })

export function reserve(unit: Unit, request: Case): Effect.Effect<Outcome> {
  if (!request.authorized) return Effect.succeed({ outcome: "forbidden" })
  const { actor, workspace, intent: { key, sku, units, version } } = request
  if (![actor, workspace, key, sku].every(value => typeof value === "string" && identifier.test(value)) ||
      !Number.isInteger(units) || units < 1 || units > 2147483647 ||
      !Number.isSafeInteger(version) || version < 0 || version === Number.MAX_SAFE_INTEGER) {
    return Effect.succeed({ outcome: "invalid" })
  }
  const scope: Key = [workspace, actor, operation, key]
  const hash = digest([operation, sku, units, version])
  const resolveReceipt = (ports: Ports) => Effect.gen(function* () {
    yield* ports.lock(scope)
    const receipt = yield* ports.receipt(scope)
    if (receipt && receipt.hash !== hash) return yield* Effect.fail(new Rejection("key_conflict"))
    return receipt
  })
  return unit.with(ports => Effect.gen(function* () {
    const previous = yield* resolveReceipt(ports)
    if (previous) return result("replayed", previous)
    const current = yield* ports.stock(workspace, sku)
    if (!current) return yield* Effect.fail(new Rejection("not_found"))
    if (current.version !== version) return yield* Effect.fail(new Rejection("version_conflict"))
    if (current.available < units) return yield* Effect.fail(new Rejection("insufficient_stock"))
    const next = yield* ports.update(current, units)
    if (!next) return yield* Effect.fail(new Rejection("version_conflict"))
    const eventId = "inventory." + digest(scope)
    yield* ports.appendEvent({
      id: eventId, workspace, type: "inventory.reserved", version: 1,
      payload: { sku, units, available: next.available, version: next.version },
    })
    yield* ports.appendAudit({ eventId, key: scope, sku, units, version: next.version })
    const receipt = { hash, eventId, available: next.available, version: next.version }
    yield* ports.appendReceipt(scope, receipt)
    return result("committed", receipt)
  })).pipe(Effect.catch(error => {
    if (error instanceof Rejection) return Effect.succeed({ outcome: error.outcome })
    if (!(error instanceof Uncertain)) return Effect.succeed({ outcome: "unavailable" })
    return unit.with(resolveReceipt).pipe(
      Effect.map(receipt => receipt ? result("replayed", receipt) : { outcome: "uncertain" }),
      Effect.catch(failure => Effect.succeed({ outcome: failure instanceof Rejection ? failure.outcome : "uncertain" })),
    )
  }))
}
