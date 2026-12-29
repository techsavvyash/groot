import { test } from "node:test"
import assert from "node:assert/strict"
import { Effect } from "effect"
import { PreviewService } from "../dist/modules/invoices/app/preview.js"
import { PlanStore } from "../dist/modules/invoices/ports/outbound/plan-store.js"
import { PlansService } from "../dist/modules/invoices/app/plans.js"
import { Memory } from "../dist/modules/invoices/adapters/outbound/memory.js"
import { handle } from "../dist/modules/invoices/adapters/inbound/mcp/preview-plan.js"
test("MCP composes preview and splitting services", async () => {
  const preview = await Effect.runPromise(PreviewService),
    store = await Effect.runPromise(Memory)
  const plans = await Effect.runPromise(
    Effect.provideService(PlansService, PlanStore, store),
  )
  assert.deepEqual(
    await Effect.runPromise(
      handle(preview, plans, { units: 12, price_paise: 10000, payments: 3 }),
    ),
    { total_paise: 114000, instalments_paise: [38000, 38000, 38000] },
  )
})
