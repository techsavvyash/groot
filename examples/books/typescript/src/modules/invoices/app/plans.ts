import * as Effect from "effect/Effect"
import { PlanStore } from "../ports/outbound/plan-store.js"
export const PlansService = Effect.gen(function* () {
  const store = yield* PlanStore
  const counts = () =>
    Effect.mapError(store.counts(), () => ({
      _tag: "PlanStoreUnavailable" as const,
    }))
  return {
    counts,
    split: (total: number, count: number) =>
      Effect.gen(function* () {
        if (
          !Number.isSafeInteger(total) ||
          !Number.isSafeInteger(count) ||
          count < 1 ||
          count > 120 ||
          total < count
        )
          return yield* Effect.fail({ _tag: "PlanUnavailable" as const })
        const available = yield* counts()
        if (!available.includes(count))
          return yield* Effect.fail({ _tag: "PlanUnavailable" as const })
        const amount = Math.floor(total / count)
        const result = Array.from({ length: count }, () => amount)
        result[0] = amount + (total % count)
        return result
      }),
  }
})
