import { Effect, Schema } from "effect"
import type * as Context from "effect/Context"
import type { Quote } from "../../../ports/inbound/quote.js"

export const Input = Schema.Struct({ parcel: Schema.String })
export const Output = Schema.Struct({ label: Schema.String })
export const Metadata = { toolName: "calculate_rate", summary: "Price one parcel" } as const
export const declaredErrors: readonly string[] = []
export function handle(quote: Context.Service.Shape<typeof Quote>, input: typeof Input.Type) {
  return Effect.map(quote.execute(input.parcel), label => ({ label }))
}
