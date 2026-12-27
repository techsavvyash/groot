import { test } from "node:test"
import assert from "node:assert/strict"
import { Effect } from "effect"
import { PreviewService } from "../dist/modules/invoices/app/preview.js"
import { handle } from "../dist/modules/invoices/adapters/inbound/http/preview.js"
test("HTTP preview maps the shared service result", async () => {
  const preview = await Effect.runPromise(PreviewService)
  assert.deepEqual(
    await Effect.runPromise(
      handle(preview, { quantity: 12, unit_price_paise: 10000 }),
    ),
    { subtotal_paise: 120000, discount_paise: 6000, total_paise: 114000 },
  )
})
