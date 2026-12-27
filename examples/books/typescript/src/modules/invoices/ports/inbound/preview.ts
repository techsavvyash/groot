import * as Context from "effect/Context"
import type * as Effect from "effect/Effect"
import type { Totals } from "../../domain/price.js"
export class Preview extends Context.Service<
  Preview,
  {
    calculate(
      quantity: number,
      unitPaise: number,
    ): Effect.Effect<Totals, { readonly _tag: "InvalidLine" }>
  }
>()("invoices/Preview") {}
