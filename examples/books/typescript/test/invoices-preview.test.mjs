import { test } from "node:test"
import assert from "node:assert/strict"
import { Effect, Exit } from "effect"
import { PreviewService } from "../dist/modules/invoices/app/preview.js"
test("prices bounded integer lines and rounds the discount down", async () => {
  const preview = await Effect.runPromise(PreviewService)
  for (const [quantity, unit, total] of [
    [9, 10000, 90000],
    [10, 10000, 95000],
    [12, 10000, 114000],
    [11, 101, 1056],
  ])
    assert.equal(
      (await Effect.runPromise(preview.calculate(quantity, unit))).total,
      total,
    )
  for (const [quantity, unit] of [
    [0, 1],
    [100001, 1],
    [1, 1000000001],
    [1.2, 1],
    [Number.MAX_SAFE_INTEGER, 1],
  ])
    assert.equal(
      Exit.isFailure(
        await Effect.runPromiseExit(preview.calculate(quantity, unit)),
      ),
      true,
    )
})
