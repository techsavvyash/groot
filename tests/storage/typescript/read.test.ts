import assert from "node:assert/strict"
import { test } from "node:test"
import * as Effect from "effect/Effect"
import { readInventory } from "./read.ts"
import type { ReadPort, ReadRequest } from "./read.ts"
import { presentInventory } from "./read-present.ts"

test("read authorization precedes storage and one authorized page drives all views", async () => {
  let calls = 0
  const port: ReadPort = {
    list(workspace, query) {
      calls++
      assert.equal(workspace, "north")
      assert.deepEqual(query, { mode: "strong", limit: 2 })
      return Effect.succeed([
        { workspace, sku: "blue", available: 0, version: 8 },
        { workspace, sku: "red", available: 7, version: 1 },
      ])
    },
  }
  const request: ReadRequest = { workspace: "north", actor: "alex", authorized: false, canReserve: true, query: { mode: "strong", limit: 2 } }
  assert.deepEqual(await Effect.runPromise(readInventory(port, request)), { outcome: "forbidden" })
  assert.equal(calls, 0)
  const outcome = await Effect.runPromise(readInventory(port, { ...request, authorized: true }))
  assert.equal(calls, 1)
  assert.deepEqual(presentInventory(outcome), {
    outcome: "ok", mode: "strong",
    data: [
      { sku: "blue", available: 0, version: 8, actions: [] },
      { sku: "red", available: 7, version: 1, actions: ["reserve"] },
    ],
    screen: [
      { label: "blue · 0 available", version: 8, reserve: false },
      { label: "red · 7 available", version: 1, reserve: true },
    ],
    tool: [
      { sku: "blue", available: 0, version: 8, reserve: false },
      { sku: "red", available: 7, version: 1, reserve: true },
    ],
  })
})
