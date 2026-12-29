import * as Effect from "effect/Effect"
export const Memory = Effect.succeed({
  counts: () => Effect.sync(() => [1, 3] as readonly number[]),
})
