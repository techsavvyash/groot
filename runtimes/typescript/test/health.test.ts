import assert from "node:assert/strict"
import { test } from "node:test"
import * as Effect from "effect/Effect"
import { health } from "../src/index.ts"

test("health runs without any external services", () => {
  assert.deepEqual(Effect.runSync(health), { status: "ok" })
})
