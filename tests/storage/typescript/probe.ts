import { statSync } from "node:fs"
import path from "node:path"
import { createInterface } from "node:readline"
import * as Effect from "effect/Effect"
import { reserve } from "./command.ts"
import type { Case } from "./command.ts"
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
  const cases: Case[] = []
  for await (const line of lines) if (line.trim()) cases.push(JSON.parse(line))
  await Effect.runPromise(Effect.provide(Effect.gen(function* () {
    const unit = yield* isolatedPostgres
    for (const request of cases) {
      const result = yield* reserve(unit, request)
      process.stdout.write(JSON.stringify(result) + "\n")
    }
  }), fromDSN(dsn)))
} catch {
  process.stderr.write("TypeScript storage probe failed\n")
  process.exitCode = 1
}
