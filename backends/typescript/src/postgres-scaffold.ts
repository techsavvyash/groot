import { createHash } from "node:crypto"

export const storeMethods = "{ save(key: string, value: string): Effect.Effect<void, unknown>; load(key: string): Effect.Effect<string | undefined, unknown> }"
export const memoryStore = `Effect.sync(() => {
  const values = new Map<string, string>()
  return {
    save: (key: string, value: string) => Effect.sync(() => { values.set(key, value) }),
    load: (key: string) => Effect.sync(() => values.get(key)),
  }
})`

export function postgresAdapter(feature: string, name: string, store: boolean) {
  const key = `${feature}.${name}.dsn`.replaceAll("-", "_")
  const normalized = `${feature}_${name}_entries`.replaceAll("-", "_")
  const table = normalized.length <= 63 ? normalized : normalized.slice(0, 50) + "_" +
    createHash("sha256").update(normalized).digest("hex").slice(0, 12)
  return {
    imports: `import * as Redacted from "effect/Redacted"
import { connectPostgres } from "@groot/typescript-storage"
import { Settings } from "../../../../settings.js"
`,
    acquisition: `Effect.gen(function* () {
  const settings = yield* Settings
  const snapshot = yield* settings.snapshot
  const field = Object.keys(settings.fieldKeys).find(name => Object.getOwnPropertyDescriptor(settings.fieldKeys, name)?.value === ${JSON.stringify(key)}) as keyof typeof snapshot | undefined
  const secret = field === undefined ? undefined : snapshot[field]
  if (!Redacted.isRedacted(secret)) return yield* Effect.fail(new Error("Configured PostgreSQL credential is missing"))
  const dsn = Redacted.value(secret)
  if (typeof dsn !== "string" || !dsn) return yield* Effect.fail(new Error("Configured PostgreSQL credential is missing"))
  const sql = yield* Effect.mapError(connectPostgres(Redacted.make(dsn)), () => new Error("Invalid PostgreSQL connection configuration"))
  yield* Effect.mapError(sql\`SELECT 1\`, () => new Error("Configured PostgreSQL is unavailable"))
  ${store ? `yield* Effect.mapError(sql\`SELECT store_key,store_value FROM ${table} WHERE false\`, () => new Error("Apply the adapter's database migration before startup"))
  return {
    save: (key: string, value: string) => Effect.asVoid(sql\`INSERT INTO ${table}(store_key,store_value) VALUES (\${key},\${value}) ON CONFLICT(store_key) DO UPDATE SET store_value=EXCLUDED.store_value\`),
    load: (key: string) => Effect.map(sql<{ store_value: string }>\`SELECT store_value FROM ${table} WHERE store_key=\${key}\`, rows => rows[0]?.store_value),
  }` : `return yield* Effect.fail(new Error("Implement the application-specific PostgreSQL port operations"))`}
})`,
    migration: store ? {
      name: `001_${table}.sql`,
      sql: `CREATE TABLE ${table} (\n    store_key text PRIMARY KEY,\n    store_value text NOT NULL\n);\n`,
    } : undefined,
  }
}
