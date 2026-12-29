import * as Context from "effect/Context"
import * as Effect from "effect/Effect"
import * as Schema from "effect/Schema"
import type { Preview } from "../../../ports/inbound/preview.js"
export const Input = Schema.Struct({
  quantity: Schema.Int.check(
    Schema.isGreaterThanOrEqualTo(1),
    Schema.isLessThanOrEqualTo(100000),
  ),
  unit_price_paise: Schema.Int.check(
    Schema.isGreaterThanOrEqualTo(1),
    Schema.isLessThanOrEqualTo(1000000000),
  ),
})
export const Output = Schema.Struct({
  subtotal_paise: Schema.Int,
  discount_paise: Schema.Int,
  total_paise: Schema.Int,
})
export const Metadata = {
  method: "POST",
  path: "/v1/invoices/preview",
  operationId: "previewInvoice",
  strictInput: true,
  validationStatus: 422,
} as const
export const declaredErrors = ["invoices.invalid_line"] as const
export function handle(
  preview: Context.Service.Shape<typeof Preview>,
  input: typeof Input.Type,
): Effect.Effect<typeof Output.Type, unknown> {
  return Effect.map(
    preview.calculate(input.quantity, input.unit_price_paise),
    (totals) => ({
      subtotal_paise: totals.subtotal,
      discount_paise: totals.discount,
      total_paise: totals.total,
    }),
  )
}
