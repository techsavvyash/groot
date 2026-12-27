import { statSync } from "node:fs"
import path from "node:path"
import { createInterface } from "node:readline"
import * as Effect from "effect/Effect"
import { PgClient } from "@effect/sql-pg"
import { enqueue, outbox } from "../../../runtimes/typescript-storage/src/index.ts"
import { reserve } from "./command.ts"
import type { Case } from "./command.ts"
import { readInventory } from "./read.ts"
import { presentInventory } from "./read-present.ts"
import type { ReadRequest } from "./read.ts"
import { fromDSN, isolatedPostgres } from "./postgres.ts"

try {
  const dsn = process.env.GROOT_TEST_POSTGRES ?? ""
  const url = new URL(dsn)
  const host = url.searchParams.get("host") ?? ""
  if (url.protocol !== "postgresql:" || url.username !== "groot_test" || url.password !== "" ||
      !path.isAbsolute(host) || !statSync(host).isDirectory() || (statSync(host).mode & 0o077) !== 0) {
    throw new Error("Storage fixture requires a private Unix socket")
  }
  const lines = createInterface({ input: process.stdin, crlfDelay: Infinity })
  const input = lines[Symbol.asyncIterator]()
  try {
    await Effect.runPromise(Effect.provide(Effect.gen(function* () {
      const { unit, reader } = yield* isolatedPostgres
      const sql = yield* PgClient.PgClient
      while (true) {
        const line = yield* Effect.tryPromise(() => input.next())
        if (line.done) return
        if (!line.value.trim()) continue
        const request: Case | ReadRequest | { schedule: { id: string, after: string } } | { claim: true } = JSON.parse(line.value)
        let result: unknown
        if ("schedule" in request) {
          const { id, after } = request.schedule
          yield* sql.withTransaction(enqueue(sql, { id, workspace: "north", type: "reminder", version: 1, payload: {} },
            { deliverAfter: new Date(after) }))
          result = id
        } else if ("claim" in request) {
          result = (yield* outbox(sql).claim(10, 30_000)).map(lease => lease.event.id)
        } else {
          result = "query" in request ? presentInventory(yield* readInventory(reader, request)) : yield* reserve(unit, request)
        }
        yield* Effect.tryPromise(() => new Promise<void>((resolve, reject) =>
          process.stdout.write(JSON.stringify(result) + "\n", error => error ? reject(error) : resolve())))
      }
    }), fromDSN(dsn)))
  } finally {
    lines.close()
  }
} catch {
  process.stderr.write("TypeScript storage probe failed\n")
  process.exitCode = 1
}
