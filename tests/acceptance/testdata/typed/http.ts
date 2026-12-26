import { Effect, Schema as S } from "effect"
import type * as Context from "effect/Context"
import type { Quote } from "../../../ports/inbound/quote.js"

const Code = S.String.check(S.isMinLength(3))
const Line = S.Struct({ sku: Code, zone: S.Literals(["city", "remote"]) })
export const Input = S.Struct({ items: S.Array(Line), note: S.optionalKey(S.NullOr(S.String)) })
export const Output = S.Struct({ receipt: S.Struct({ sku: S.String, count: S.Number }) })
export const Metadata = { method: "POST", path: "/v2/rates", summary: "Price a shipment" } as const
export const declaredErrors: readonly string[] = []

export function handle(quote: Context.Service.Shape<typeof Quote>, input: typeof Input.Type) {
  return Effect.map(quote.execute(input.items[0]?.sku ?? "empty"), sku => ({
    receipt: { sku, count: input.items.length }
  }))
}
