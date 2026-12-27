import * as Context from "effect/Context"
import * as Effect from "effect/Effect"
import * as Schema from "effect/Schema"
import type { PlanLister } from "../../../ports/inbound/plan-lister.js"
export const Input = Schema.Struct({})
export const Output = Schema.Struct({
  counts: Schema.Array(Schema.Int).check(Schema.isMaxLength(120)),
})
export const Metadata = {
  method: "GET",
  path: "/v1/payment-plans",
  operationId: "listPaymentPlans",
} as const
export const declaredErrors = ["invoices.plan_store_unavailable"] as const
export function handle(
  plans: Context.Service.Shape<typeof PlanLister>,
  _input: typeof Input.Type,
): Effect.Effect<typeof Output.Type, unknown> {
  return Effect.map(plans.counts(), (counts) => ({ counts }))
}
