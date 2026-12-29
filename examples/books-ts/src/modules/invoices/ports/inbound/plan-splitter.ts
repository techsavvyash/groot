import * as Context from "effect/Context"
import type * as Effect from "effect/Effect"
export class PlanSplitter extends Context.Service<
  PlanSplitter,
  {
    split(
      total: number,
      count: number,
    ): Effect.Effect<
      readonly number[],
      { readonly _tag: "PlanUnavailable" | "PlanStoreUnavailable" }
    >
  }
>()("invoices/PlanSplitter") {}
