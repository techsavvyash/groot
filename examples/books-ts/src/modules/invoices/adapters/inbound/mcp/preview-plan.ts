import * as Context from "effect/Context"
import * as Effect from "effect/Effect"
import * as Schema from "effect/Schema"
import type { Preview } from "../../../ports/inbound/preview.js"
import type { PlanSplitter } from "../../../ports/inbound/plan-splitter.js"
export const Input = Schema.Struct({
  units: Schema.Int,
  price_paise: Schema.Int,
  payments: Schema.Int,
})
export const Output = Schema.Struct({
  total_paise: Schema.Int,
  instalments_paise: Schema.Array(Schema.Int).check(
    Schema.isMinLength(1),
    Schema.isMaxLength(120),
  ),
})
export const Metadata = {
  toolName: "preview_payment_plan",
  summary: "Preview an invoice and split its discounted total into payments",
  readOnly: true,
  strictInput: true,
} as const
export const declaredErrors = [
  "invoices.invalid_line",
  "invoices.plan_unavailable",
  "invoices.plan_store_unavailable",
] as const
export function handle(
  preview: Context.Service.Shape<typeof Preview>,
  plans: Context.Service.Shape<typeof PlanSplitter>,
  input: typeof Input.Type,
): Effect.Effect<typeof Output.Type, unknown> {
  return Effect.gen(function* () {
    const totals = yield* preview.calculate(input.units, input.price_paise)
    const instalments = yield* plans.split(totals.total, input.payments)
    return { total_paise: totals.total, instalments_paise: instalments }
  })
}
