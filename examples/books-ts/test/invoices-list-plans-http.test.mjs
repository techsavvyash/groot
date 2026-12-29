import { test } from "node:test"
import assert from "node:assert/strict"
import { Effect } from "effect"
import { handle } from "../dist/modules/invoices/adapters/inbound/http/list-plans.js"
test("HTTP plans expose the lister result", async () => {
  assert.deepEqual(
    await Effect.runPromise(
      handle({ counts: () => Effect.succeed([1, 3]) }, {}),
    ),
    { counts: [1, 3] },
  )
})
