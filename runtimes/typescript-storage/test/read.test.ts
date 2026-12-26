import assert from "node:assert/strict"
import { test } from "node:test"
import * as Effect from "effect/Effect"
import { cursorCodec, InvalidCursor, readThrough } from "../src/index.ts"
import type { Cache } from "../src/index.ts"

const scope = { workspace: "north", visibility: "member", filter: "available", version: "12", query: "inventory" }

test("signed cursor follows authorized scope and data version", () => {
  const codec = cursorCodec(Buffer.alloc(32, 1), 60_000)
  const cursor = codec.encode(scope, "last-sku")
  assert.equal(codec.decode(scope, cursor), "last-sku")
  for (const changed of [
    { workspace: "south" }, { visibility: "admin" }, { filter: "all" }, { version: "13" }, { query: "other" },
  ]) assert.throws(() => codec.decode({ ...scope, ...changed }, cursor), InvalidCursor)
  assert.throws(() => codec.decode(scope, cursor + "!"), InvalidCursor)
  assert.throws(() => cursorCodec(Buffer.alloc(32, 2), 60_000).decode(scope, cursor), InvalidCursor)
})

test("cache isolates visibility and version and bypasses unavailable or sensitive reads", async () => {
  let reads = 0
  let broken = false
  const values = new Map<string, number>()
  const cache: Cache<number> = {
    get: key => Effect.suspend(() => broken ? Effect.fail("unavailable") : Effect.succeed(values.get(key))),
    put: (key, value, ttl) => Effect.suspend(() => broken ? Effect.fail("unavailable") : Effect.sync(() => {
      assert.equal(ttl, 100)
      values.set(key, value)
    })),
  }
  const read = (at = scope, bypass = false) => Effect.runPromise(readThrough(cache, at, {
    ttlMilliseconds: 100, bypass,
  }, Effect.sync(() => ++reads)))
  assert.equal(await read(), 1)
  assert.equal(await read(), 1)
  assert.equal(await read({ ...scope, visibility: "admin" }), 2)
  assert.equal(await read({ ...scope, workspace: "south" }), 3)
  assert.equal(await read({ ...scope, version: "13" }), 4)
  assert.equal(await read(scope, true), 5)
  broken = true
  assert.equal(await read(), 6)
  broken = false
  assert.equal(await read(), 1)
})
