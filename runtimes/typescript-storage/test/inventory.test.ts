import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { test } from "node:test"
import * as Effect from "effect/Effect"
import { reserve, Uncertain } from "../../../tests/storage/typescript/command.ts"
import type { Case, Outcome, Stock, Unit } from "../../../tests/storage/typescript/command.ts"
import { memory } from "../../../tests/storage/typescript/memory.ts"

const fixture: { seed: Stock[]; cases: (Case & { name: string; expect: Outcome & { commits: number } })[]; final: Stock[] } =
  JSON.parse(readFileSync(new URL("../../../tests/storage/scenarios.json", import.meta.url), "utf8"))

test("memory and shared command cases agree on committed stock and result receipts", async () => {
  const store = memory(fixture.seed)
  for (const request of fixture.cases) {
    const { commits, ...expected } = request.expect
    assert.deepEqual(await Effect.runPromise(reserve(store.unit, request)), expected, request.name)
    const state = store.read()
    for (const count of [state.audit.length, state.events.length, state.receipts]) assert.equal(count, commits)
  }
  const sorted = (data: readonly Stock[]) => [...data].sort((a, b) => (a.workspace + a.sku).localeCompare(b.workspace + b.sku))
  assert.deepEqual(sorted(store.read().stock), sorted(fixture.final))
})

test("failing callback rolls back and uncertain commit is resolved from one write", async () => {
  const request = fixture.cases[1]!
  let fail = true
  const store = memory(fixture.seed, () => fail ? Effect.fail(new Error("test rollback")) : Effect.void)
  assert.deepEqual(await Effect.runPromise(reserve(store.unit, request)), { outcome: "unavailable" })
  assert.deepEqual(store.read().stock, fixture.seed)
  assert.equal(store.read().receipts, 0)
  fail = false
  let calls = 0
  const unit: Unit = {
    with: work => Effect.flatMap(store.unit.with(work), value =>
      ++calls === 1 ? Effect.fail(new Uncertain()) : Effect.succeed(value)),
  }
  assert.deepEqual(await Effect.runPromise(reserve(unit, request)), { outcome: "replayed", available: 7, version: 1 })
  assert.equal(store.read().receipts, 1)
  assert.equal(calls, 2)
})
