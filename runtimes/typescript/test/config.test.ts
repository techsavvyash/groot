import assert from "node:assert/strict"
import { test } from "node:test"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import * as Context from "effect/Context"
import * as Deferred from "effect/Deferred"
import * as Effect from "effect/Effect"
import * as Redacted from "effect/Redacted"
import { Config } from "../src/index.ts"

const schema = Config.group("payments", {
  max: Config.integer("max_amount", {
    default: 10,
    min: 1,
    lifecycle: "reloadable",
  }),
  storage: Config.provider("storage.provider", {
    values: ["memory", "postgres"],
    default: "memory",
  }),
  password: Config.secret("password", {
    required: true,
    when: { key: "payments.storage.provider", equals: "postgres" },
  }),
})
test("precedence, selection, redaction and atomic reload", async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-config-"))
  try {
    fs.writeFileSync(
      path.join(dir, "default.yaml"),
      "payments:\n  max_amount: 20\n",
    )
    fs.writeFileSync(
      path.join(dir, "development.yaml"),
      "payments:\n  max_amount: 30\n",
    )
    fs.writeFileSync(
      path.join(dir, "local.yaml"),
      "payments:\n  max_amount: 40\n",
    )
    const env: Record<string, string> = { GROOT_PAYMENTS__MAX_AMOUNT: "60" }
    const config = await Effect.runPromise(
      Config.make(schema, {
        directory: dir,
        env,
        external: Effect.succeed({ payments: { max_amount: 50 } }),
      }),
    )
    const first = await Effect.runPromise(config.service.snapshot)
    assert.equal(first.max, 60)
    assert.ok(Object.isFrozen(first))
    env.GROOT_PAYMENTS__MAX_AMOUNT = "70"
    assert.equal((await Effect.runPromise(config.reload)).max, 70)
    assert.equal(first.max, 60)
    env.GROOT_PAYMENTS__MAX_AMOUNT = "0"
    await assert.rejects(Effect.runPromise(config.reload))
    assert.equal((await Effect.runPromise(config.service.snapshot)).max, 70)
    env.GROOT_PAYMENTS__MAX_AMOUNT = "80"
    env.GROOT_PAYMENTS__STORAGE__PROVIDER = "postgres"
    await assert.rejects(Effect.runPromise(config.reload), /payments.password/)
    env.GROOT_PAYMENTS__PASSWORD = "shh"
    await assert.rejects(Effect.runPromise(config.reload), /startup setting/)
    const postgres = await Effect.runPromise(
      Config.make(schema, { directory: dir, env }),
    )
    const snap = await Effect.runPromise(postgres.service.snapshot)
    assert.equal(Redacted.value(snap.password!), "shh")
    assert.ok(!JSON.stringify(snap).includes("shh"))
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})
test("context layer and typed definitions", async () => {
  class Settings extends Context.Service<
    Settings,
    Config.ConfigService<typeof schema.fields>
  >()("Settings") {}
  const value = await Effect.runPromise(
    Effect.provide(
      Effect.flatMap(Settings, (s) => s.snapshot),
      Config.layer(Settings, schema, { directory: "/nonexistent", env: {} }),
    ),
  )
  assert.equal(value.max, 10)
  assert.equal(schema.definitions[0]?.key, "payments.max_amount")
})

test("preserves int64 precision and rejects malformed input without disclosing secrets", async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-int64-"))
  try {
    const spec = Config.group("limits", {
      count: Config.int64("count", { required: true, lifecycle: "reloadable" }),
    })
    fs.writeFileSync(
      path.join(dir, "default.yaml"),
      "limits:\n  count: 9223372036854775807\n",
    )
    const store = await Effect.runPromise(
      Config.make(spec, { directory: dir, env: {} }),
    )
    assert.equal(
      (await Effect.runPromise(store.service.snapshot)).count,
      9223372036854775807n,
    )
    assert.match(
      JSON.stringify(await Effect.runPromise(store.service.snapshot)),
      /"9223372036854775807"/,
    )
    fs.writeFileSync(
      path.join(dir, "default.yaml"),
      "limits: [sensitive-value\n",
    )
    await assert.rejects(
      Effect.runPromise(store.reload),
      (e) => !String(e).includes("sensitive-value"),
    )
    assert.equal(
      (await Effect.runPromise(store.service.snapshot)).count,
      9223372036854775807n,
    )
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})
test("concurrent readers see complete snapshots", async () => {
  const env: Record<string, string> = {}
  const spec = Config.group("limits", {
    a: Config.integer("a", { default: 1, lifecycle: "reloadable" }),
    b: Config.integer("b", { default: 1, lifecycle: "reloadable" }),
  })
  const store = await Effect.runPromise(
    Config.make(spec, { directory: "/nonexistent", env }),
  )
  env.GROOT_LIMITS__A = "2"
  env.GROOT_LIMITS__B = "2"
  const [, ...snapshots] = await Promise.all([
    Effect.runPromise(store.reload),
    ...Array.from({ length: 20 }, () =>
      Effect.runPromise(store.service.snapshot),
    ),
  ])
  for (const s of snapshots) assert.equal(s.a, s.b)
})

test("combines conditional groups, supports aliases and rejects sensitive defaults", async () => {
  const selector = Config.group("payments", {
    storage: Config.provider("storage.provider", {
      values: ["memory", "postgres"],
      default: "memory",
    }),
  })
  const postgres = Config.group("postgres", {
    dsn: Config.secret("dsn", {
      required: true,
      when: { key: "payments.storage.provider", equals: "postgres" },
      aliases: ["old_dsn", "GROOT_POSTGRES_SECRET"],
    }),
  })
  const combined = Config.combine(selector, postgres)
  await assert.rejects(
    Effect.runPromise(
      Config.make(combined, {
        directory: "/nonexistent",
        env: { GROOT_PAYMENTS__STORAGE__PROVIDER: "postgres" },
      }),
    ),
    /postgres.dsn/,
  )
  const store = await Effect.runPromise(
    Config.make(combined, {
      directory: "/nonexistent",
      env: {
        GROOT_PAYMENTS__STORAGE__PROVIDER: "postgres",
        GROOT_POSTGRES_SECRET: "abc",
      },
    }),
  )
  assert.equal(
    Redacted.value((await Effect.runPromise(store.service.snapshot)).dsn!),
    "abc",
  )
  assert.throws(
    () =>
      Config.group("unsafe", {
        password: Config.secret("password", { default: "no" }),
      }),
    /sensitive defaults/,
  )
})

test("strict mode rejects unknown file and external keys", async () => {
  const spec = Config.group("app", {
    count: Config.integer("count", { default: 1 }),
  })
  await assert.rejects(
    Effect.runPromise(
      Config.make(spec, {
        directory: "/nonexistent",
        env: {},
        strict: true,
        external: Effect.succeed({ app: { typo: 4 } }),
      }),
    ),
    /unknown configuration key/,
  )
  const store = await Effect.runPromise(
    Config.make(spec, {
      directory: "/nonexistent",
      env: {},
      strict: true,
      external: Effect.succeed({ app: { count: 2 } }),
    }),
  )
  assert.equal((await Effect.runPromise(store.service.snapshot)).count, 2)
})

test("rejects duplicate flattened keys, quoted integers and YAML tags without leaking", async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-yaml-"))
  const schema = Config.group("payments", {
    amount: Config.integer("amount", { required: true }),
  })
  try {
    for (const content of [
      "payments: {amount: 1}\npayments.amount: 2\n",
      "payments: {amount: '1'}\n",
      "payments: {amount: !secret private-token}\n",
    ]) {
      fs.writeFileSync(path.join(dir, "default.yaml"), content)
      await assert.rejects(
        Effect.runPromise(Config.make(schema, { directory: dir, env: {} })),
        (e) => !String(e).includes("private-token"),
      )
    }
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test("pinned operation keeps values and provenance across concurrent reload", async () => {
  const env: Record<string, string> = {}
  const spec = Config.group("app", { amount: Config.integer("amount", { default: 1, lifecycle: "reloadable" }) })
  const store = await Effect.runPromise(Config.make(spec, { directory: "/nonexistent", env }))
  const pinned = await Effect.runPromise(store.service.pin)
  assert.equal((await Effect.runPromise(pinned.snapshot)).amount, 1)
  env.GROOT_APP__AMOUNT = "2"
  await Effect.runPromise(store.reload)
  assert.equal((await Effect.runPromise(pinned.snapshot)).amount, 1)
  assert.equal((await Effect.runPromise(pinned.explain("app.amount")))?.source, "default")
  assert.equal((await Effect.runPromise(store.service.snapshot)).amount, 2)
  assert.equal((await Effect.runPromise(store.service.explain("app.amount")))?.source, "GROOT_APP__AMOUNT")
})

test("watch reports a bounded redacted failure and preserves the last snapshot", async () => {
  const env: Record<string, string> = {}
  const spec = Config.group("app", { amount: Config.integer("amount", { default: 1, min: 1, lifecycle: "reloadable" }) })
  const store = await Effect.runPromise(Config.make(spec, { directory: "/nonexistent", env }))
  const errors: string[] = []
  await Effect.runPromise(Effect.scoped(Effect.gen(function* () {
    const reported = yield* Deferred.make<void>()
    yield* Config.watch(store, 5, error => {
      errors.push(error.message)
      Deferred.doneUnsafe(reported, Effect.void)
    })
    env.GROOT_APP__AMOUNT = "secret-invalid-value"
    yield* Effect.timeout(Deferred.await(reported), 2000)
  })))
  assert.ok(errors.length > 0)
  assert.ok(errors.every(error => error === "configuration reload failed"))
  assert.equal((await Effect.runPromise(store.service.snapshot)).amount, 1)
})

test("operation pins captured services and provenance across stores and child fibers", async () => {
  const env1: Record<string, string> = {}, env2: Record<string, string> = {}
  const schema = Config.group("limits", { amount: Config.integer("amount", { default: 10, lifecycle: "reloadable" }) })
  const first = await Effect.runPromise(Config.make(schema, { directory: "/nonexistent", env: env1 }))
  const second = await Effect.runPromise(Config.make(schema, { directory: "/nonexistent", env: env2 }))
  await Effect.runPromise(Config.pinOperation(Effect.gen(function* () {
    assert.equal((yield* first.service.snapshot).amount, 10)
    env1.GROOT_LIMITS__AMOUNT = "20"
    yield* first.reload
    assert.equal((yield* first.service.snapshot).amount, 10)
    assert.equal((yield* first.service.explain("limits.amount"))?.source, "default")
    assert.equal(yield* Effect.all([Effect.map(first.service.snapshot, s => s.amount)], { concurrency: "unbounded" }).pipe(Effect.map(values => values[0])), 10)
    assert.equal((yield* second.service.snapshot).amount, 10)
  })))
  assert.equal((await Effect.runPromise(first.service.snapshot)).amount, 20)
  assert.equal((await Effect.runPromise(second.service.snapshot)).amount, 10)
})

test("resolves only public startup string transport expressions", async () => {
  const schema = Config.group("shipping", {
    prefix: Config.string("prefix", { default: "/api", lifecycle: "startup" }),
    mutable: Config.string("mutable", { default: "x", lifecycle: "reloadable" }),
    secret: Config.secret("secret", { lifecycle: "startup" }),
  })
  const store = await Effect.runPromise(Config.make(schema, { directory: "/nonexistent", env: {} }))
  assert.deepEqual(await Effect.runPromise(Config.resolveTransportMetadata(store.service, { path: { concat: [{ config: "shipping.prefix" }, "/quote"] }, toolName: "shipping_quote" })), { path: "/api/quote", toolName: "shipping_quote" })
  for (const path of ["/healthz", "/readyz/child", "/openapi.json", "/docs/x", "/mcp"]) await assert.rejects(Effect.runPromise(Config.resolveTransportMetadata(store.service, { path })))
  for (const key of ["shipping.mutable", "shipping.secret", "shipping.unknown"]) await assert.rejects(Effect.runPromise(Config.resolveStartupString(store.service, { config: key })))
})
