// Exercise the public Effect runtime in a separate process, exactly as a consumer does.
import { readFileSync } from "node:fs"
import { Effect } from "effect"
import { Config } from "../../../runtimes/typescript/dist/index.js"

const schema = Config.combine(
  Config.group("payments", {
    amount: Config.int64("max_amount", {default: 10, min: 1, lifecycle: "reloadable", aliases: ["previous_amount"]}),
    enabled: Config.boolean("enabled", {default: true, lifecycle: "reloadable"}),
    provider: Config.provider("storage.provider", {values: ["memory","postgres"], default: "memory"})
  }),
  Config.group("postgres", {
    connections: Config.integer("max_connections", {default: 5, min: 1}),
    dsn: Config.secret("dsn", {required: true, when: {key: "payments.storage.provider", equals: "postgres"}})
  })
)
for (const row of JSON.parse(readFileSync(0, "utf8"))) {
  const probe = Effect.gen(function*() {
    const store = yield* Config.make(schema, {
      strict: true, directory: row.dir, env: row.env,
      ...(row.external ? {external: Effect.succeed(row.external)} : {})
    })
    const report = yield* store.service.explain(row.key)
    if (!report) throw new Error("undefined fixture key")
    return report
  })
  const report = await Effect.runPromise(Effect.catch(probe, failure => Effect.succeed({error: failure.message})))
  console.log(JSON.stringify(report, (_k, v) => typeof v === "bigint" ? v.toString() : v))
}
