import * as Effect from "effect/Effect"
import type * as Redacted from "effect/Redacted"
import { PgClient } from "@effect/sql-pg"
import * as Reactivity from "effect/reactivity/Reactivity"

export function connectPostgres(dsn: Redacted.Redacted<string>) {
  return Effect.provide(PgClient.make({
    url: dsn,
    maxConnections: 8,
    acquireTimeout: "5 seconds",
    connectTimeout: "5 seconds",
  }), Reactivity.layer)
}
