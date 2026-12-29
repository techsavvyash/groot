import * as Effect from "effect/Effect"
import { price } from "../domain/price.js"
export const PreviewService = Effect.succeed({
  calculate: (quantity: number, unitPaise: number) => {
    const totals = price(quantity, unitPaise)
    return totals
      ? Effect.succeed(totals)
      : Effect.fail({ _tag: "InvalidLine" as const })
  },
})
