import * as Context from "effect/Context"
import type * as Effect from "effect/Effect"
export class PlanStore extends Context.Service<
  PlanStore,
  { counts(): Effect.Effect<readonly number[], unknown> }
>()("invoices/PlanStore") {}
