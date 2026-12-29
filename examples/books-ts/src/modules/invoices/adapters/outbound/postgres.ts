import * as Effect from "effect/Effect"
import * as Redacted from "effect/Redacted"
import { connectPostgres } from "@groot/typescript-storage"
import { Settings } from "../../../../settings.js"
import type * as Context from "effect/Context"
import type { PlanStore } from "../../ports/outbound/plan-store.js"
export const Postgres = Effect.gen(function* () {
  const settings = yield* Settings
  const snapshot = yield* settings.snapshot
  const field = Object.keys(settings.fieldKeys).find(
    (name) =>
      Object.getOwnPropertyDescriptor(settings.fieldKeys, name)?.value ===
      "invoices.postgres.dsn",
  ) as keyof typeof snapshot | undefined
  const secret = field === undefined ? undefined : snapshot[field]
  if (!Redacted.isRedacted(secret))
    return yield* Effect.fail(
      new Error("Configured PostgreSQL credential is missing"),
    )
  const dsn = Redacted.value(secret)
  if (typeof dsn !== "string" || !dsn)
    return yield* Effect.fail(
      new Error("Configured PostgreSQL credential is missing"),
    )
  const sql = yield* Effect.mapError(
    connectPostgres(Redacted.make(dsn)),
    () => new Error("Invalid PostgreSQL connection configuration"),
  )
  yield* Effect.mapError(
    sql`SELECT 1`,
    () => new Error("Configured PostgreSQL is unavailable"),
  )
  yield* Effect.mapError(
    sql`SELECT payments FROM invoices_payment_plans WHERE false`,
    () => new Error("Apply the adapter's database migration before startup"),
  )
  return {
    counts: () =>
      Effect.flatMap(
        sql<{
          payments: number
        }>`SELECT payments FROM invoices_payment_plans ORDER BY payments`,
        (rows) => {
          const counts = rows.map((row) => row.payments)
          return counts.every(
            (count, i) =>
              Number.isSafeInteger(count) &&
              count >= 1 &&
              count <= 120 &&
              (i === 0 || counts[i - 1]! < count),
          )
            ? Effect.succeed(counts)
            : Effect.fail(new Error("Invalid payment plan data"))
        },
      ),
  }
}) satisfies Effect.Effect<
  Context.Service.Shape<typeof PlanStore>,
  unknown,
  unknown
>
