import assert from "node:assert/strict"
import { test } from "node:test"
import * as Context from "effect/Context"
import * as Effect from "effect/Effect"
import * as Layer from "effect/Layer"
import { Groot } from "../src/index.ts"

class PaymentCreator extends Context.Service<PaymentCreator, { create(): number }>()("PaymentCreator") {}
class PaymentRefunder extends Context.Service<PaymentRefunder, { refund(): number }>()("PaymentRefunder") {}
class Store extends Context.Service<Store, { count: number }>()("Store") {}

const PaymentService = Effect.gen(function* () {
  const store = yield* Store
  return { create: () => ++store.count, refund: () => --store.count }
})
const payments = Groot.module({
  name: "payments",
  services: Groot.services(Groot.provide(PaymentService).as(PaymentCreator, PaymentRefunder))
})

const observe = Effect.gen(function* () {
  const creator = yield* PaymentCreator
  const refunder = yield* PaymentRefunder
  assert.equal(creator, refunder)
  assert.equal(creator.create(), 1)
  assert.equal(refunder.refund(), 0)
  return creator
})

test("one acquisition and release per graph, shared by both ports", async () => {
  let acquired = 0
  let released = 0
  const scoped = Effect.acquireRelease(
    Effect.tap(PaymentService, () => Effect.sync(() => { acquired++ })),
    () => Effect.sync(() => { released++ })
  )
  const graph = Groot.module({
    name: "payments",
    services: Groot.services(
      Groot.provide(Effect.sync(() => ({ count: 0 }))).as(Store),
      Groot.provide(scoped).as(PaymentCreator, PaymentRefunder)
    )
  })
  assert.equal(acquired, 0)
  const program = Effect.provide(observe, graph.layer)
  const [one, two] = await Promise.all([Effect.runPromise(program), Effect.runPromise(program)])
  assert.notEqual(one, two)
  assert.equal(acquired, 2)
  assert.equal(released, 2)
})

test("modules compose with native layers and retain external dependencies", async () => {
  const storage = Groot.module({
    name: "store",
    services: Groot.services(Groot.provide(Effect.sync(() => ({ count: 0 }))).as(Store))
  })
  await Effect.runPromise(Effect.provide(observe, Groot.layer(storage, payments)))
  const external = Layer.succeed(Store, { count: 0 })
  await Effect.runPromise(Effect.provide(observe, Layer.provide(payments.layer, external)))
})

test("failed acquisition releases earlier providers and preserves the typed error", async () => {
  let released = false
  const graph = Groot.module({
    name: "payments",
    services: Groot.services(
      Groot.provide(Effect.acquireRelease(
        Effect.succeed({ count: 0 }),
        () => Effect.sync(() => { released = true })
      )).as(Store),
      Groot.provide(Effect.fail("offline" as const)).as(PaymentCreator)
    )
  })
  const failure: "offline" = await Effect.runPromise(Effect.flip(Effect.provide(PaymentCreator, graph.layer)))
  assert.equal(failure, "offline")
  assert.equal(released, true)
})

test("ambiguous registrations fail before acquisition", () => {
  assert.throws(() => Groot.module({
    name: "bad",
    services: Groot.services(
      Groot.provide(PaymentService).as(PaymentCreator),
      Groot.provide(PaymentService).as(PaymentRefunder)
    )
  }), /Provider declared twice/)
  const alias = Context.Service<{ create(): number }>("PaymentCreator")
  const other = Groot.module({
    name: "other",
    services: Groot.services(Groot.provide(Effect.succeed({ create: () => 0 })).as(alias))
  })
  assert.throws(() => Groot.layer(payments, other), /Ambiguous port PaymentCreator/)
})

// Compile-time assertions only. These calls must never be executed.
function typeChecks() {
  // @ts-expect-error Store is required to construct PaymentService
  Effect.runPromise(Effect.provide(observe, payments.layer))
  // @ts-expect-error PaymentService does not implement Store
  Groot.provide(PaymentService).as(PaymentCreator, Store)
  // @ts-expect-error a provider must declare at least one port
  Groot.provide(PaymentService).as()
  // @ts-expect-error the implementation does not expose refund
  Groot.provide(Effect.succeed({ create: () => 1 })).as(PaymentRefunder)
}
