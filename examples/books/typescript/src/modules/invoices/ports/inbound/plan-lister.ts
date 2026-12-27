import * as Context from "effect/Context"
import type * as Effect from "effect/Effect"
export class PlanLister extends Context.Service<
  PlanLister,
  {
    counts(): Effect.Effect<
      readonly number[],
      { readonly _tag: "PlanStoreUnavailable" }
    >
  }
>()("invoices/PlanLister") {}
