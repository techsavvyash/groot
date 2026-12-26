import * as Cause from "effect/Cause"
import * as Deferred from "effect/Deferred"
import * as Effect from "effect/Effect"
import * as Fiber from "effect/Fiber"
import * as Result from "effect/Result"
import { LeaseLost } from "./outbox.ts"
import type { DeliveryFailure, Event, Lease } from "./outbox.ts"

export class InvalidEvent extends Error {}
export class UncertainEffect extends Error {}

export interface Queue<E = unknown> {
  claim(batch: number, milliseconds: number): Effect.Effect<readonly Lease[], E>
  acknowledge(lease: Lease): Effect.Effect<void, E>
  fail(lease: Lease, failure: DeliveryFailure): Effect.Effect<void, E>
}

export interface RetryPolicy {
  readonly baseMilliseconds: number
  readonly maxMilliseconds: number
  readonly maxAttempts: number
  readonly jitter?: (window: number) => number
}

export interface RelayOptions<Error> {
  readonly queue: Queue<Error>
  readonly batchSize: number
  readonly leaseMilliseconds: number
  readonly retry: RetryPolicy
}

function failureFor(retry: RetryPolicy, lease: Lease, failure: unknown): DeliveryFailure {
  if (failure instanceof InvalidEvent) return { code: "delivery.invalid", quarantine: true }
  if (failure instanceof UncertainEffect || Cause.isTimeoutError(failure)) return { code: "delivery.uncertain", quarantine: true }
  if (lease.attempts >= retry.maxAttempts) return { code: "delivery.exhausted", quarantine: true }
  const max = Math.min(retry.maxMilliseconds, retry.baseMilliseconds * (2 ** (lease.attempts - 1)))
  const window = Math.floor(max / 2)
  const jitter = retry.jitter ? retry.jitter(window) : Math.random() * (window + 1)
  const offset = Number.isFinite(jitter) ? Math.max(0, Math.min(window, Math.floor(jitter))) : 0
  return { code: "delivery.retry", quarantine: false, delayMilliseconds: max - window + offset }
}

/** A worker lost before the fenced transition can still leave reclaimable work. */
export function relayOnce<E, R, Q>(options: RelayOptions<Q>, publish: (event: Event) => Effect.Effect<void, E, R>) {
  return Effect.gen(function* () {
    const { queue, batchSize, leaseMilliseconds, retry } = options
    if (![batchSize, leaseMilliseconds, retry.baseMilliseconds, retry.maxMilliseconds, retry.maxAttempts]
      .every(n => Number.isSafeInteger(n) && n > 0) || batchSize > 1000 || leaseMilliseconds < 2 || retry.baseMilliseconds > retry.maxMilliseconds)
      return yield* Effect.fail(new Error("Invalid relay batch, lease or retry policy"))

    const start = performance.now()
    const reserve = Math.min(Math.max(1, Math.floor(leaseMilliseconds / 4)), 1000)
    const leases = yield* queue.claim(batchSize, leaseMilliseconds)
    const report = { claimed: leases.length, leaseLost: 0, published: 0, quarantined: 0, retrying: 0 }
    for (const lease of leases) {
      const remaining = Math.floor(leaseMilliseconds - reserve - (performance.now() - start))
      if (remaining < 1) { report.leaseLost++; continue }
      const completed = yield* Deferred.make<Result.Result<void, E | UncertainEffect>>()
      const attempt = Effect.suspend(() => publish(lease.event)).pipe(
        Effect.catchCause((cause): Effect.Effect<never, E | UncertainEffect> => Cause.hasDies(cause)
          ? Effect.fail(new UncertainEffect("Delivery terminated unexpectedly")) : Effect.failCause(cause)),
      )
      const publisher = yield* Effect.forkChild(Effect.flatMap(
        Effect.result(attempt), result => Deferred.succeed(completed, result),
      ))
      // Timeout the result signal, not the publishing fiber. Persist ambiguity
      // inside the remaining lease before joining any publisher cleanup.
      const delivery = yield* Deferred.await(completed).pipe(Effect.timeoutOrElse({
        duration: remaining,
        orElse: () => Effect.succeed(Result.fail(new UncertainEffect("Delivery deadline expired"))),
      }))
      const failure = Result.isFailure(delivery) ? failureFor(retry, lease, delivery.failure) : undefined
      const transition = failure === undefined ? queue.acknowledge(lease) : queue.fail(lease, failure)
      const budget = Math.max(0, Math.floor(leaseMilliseconds - (performance.now() - start)))
      const acknowledgement = yield* Effect.result(transition.pipe(
        Effect.timeout(budget),
        Effect.ensuring(Fiber.interrupt(publisher)),
      ))
      if (Result.isFailure(acknowledgement)) {
        if (acknowledgement.failure instanceof LeaseLost) { report.leaseLost++; continue }
        return yield* Effect.fail(acknowledgement.failure)
      }
      if (failure === undefined) report.published++
      else if (failure.quarantine) report.quarantined++
      else report.retrying++
    }
    return report
  })
}
