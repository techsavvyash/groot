import assert from "node:assert/strict"
import { test } from "node:test"
import * as Context from "effect/Context"
import * as Effect from "effect/Effect"
import * as Layer from "effect/Layer"
import * as Redacted from "effect/Redacted"
import { Config, Groot } from "../src/index.ts"

class Reader extends Context.Service<Reader, { read(): string }>()("Reader") {}
class Writer extends Context.Service<Writer, { write(): string }>()("Writer") {}
const settings = Config.combine(
  Config.group("payments", {
    backend: Config.provider("storage.provider", {
      values: ["memory", "postgres"],
      default: "memory",
    }),
  }),
  Config.group("postgres", {
    dsn: Config.refine(
      Config.secret("dsn", {
        required: true,
        when: { key: "payments.storage.provider", equals: "postgres" },
      }),
      (value) => !!value && Redacted.value(value).startsWith("postgres://"),
    ),
  }),
)

test("validated selection acquires only one shared provider and releases it", async () => {
  const acquired: string[] = [],
    released: string[] = []
  const acquire = (name: string) =>
    Effect.acquireRelease(
      Effect.sync(() => {
        acquired.push(name)
        return { read: () => name, write: () => name }
      }),
      () =>
        Effect.sync(() => {
          released.push(name)
        }),
    )
  const family = Groot.family("repository")
    .as(Reader, Writer)
    .providers(
      Groot.provide(acquire("memory")).named("memory"),
      Groot.provide(acquire("postgres")).named("postgres"),
    )
  const start = (env: Record<string, string>) =>
    Effect.scoped(
      Effect.gen(function* () {
        const store = yield* Config.make(settings, {
          directory: "/nonexistent",
          env,
        })
        const snapshot = yield* store.service.snapshot
        const selected = family.select(snapshot.backend)
        const context = yield* Layer.build(selected.layer)
        const reader = Context.get(context, Reader),
          writer = Context.get(context, Writer)
        assert.equal(reader, writer)
        return reader.read()
      }),
    )
  assert.equal(await Effect.runPromise(start({})), "memory")
  assert.deepEqual(acquired, ["memory"])
  await assert.rejects(
    Effect.runPromise(start({ GROOT_PAYMENTS__STORAGE__PROVIDER: "postgres" })),
    /postgres.dsn/,
  )
  await assert.rejects(
    Effect.runPromise(start({ GROOT_PAYMENTS__STORAGE__PROVIDER: "invalid" })),
    /invalid selection/,
  )
  await assert.rejects(
    Effect.runPromise(
      start({
        GROOT_PAYMENTS__STORAGE__PROVIDER: "postgres",
        GROOT_POSTGRES__DSN: "bad-secret",
      }),
    ),
    /invalid value/,
  )
  assert.deepEqual(acquired, ["memory"])
  assert.equal(
    await Effect.runPromise(
      start({
        GROOT_PAYMENTS__STORAGE__PROVIDER: "postgres",
        GROOT_POSTGRES__DSN: "postgres://ok",
      }),
    ),
    "postgres",
  )
  assert.deepEqual(acquired, ["memory", "postgres"])
  assert.deepEqual(released, ["memory", "postgres"])
  assert.throws(() => family.select("invalid" as "memory"), /Unknown provider/)
})

function types() {
  Groot.family("broken")
    .as(Reader, Writer)
    // @ts-expect-error candidates must implement both ports
    .providers(Groot.provide(Effect.succeed({ read: () => "" })).named("bad"))
}

test("top-level module chooses a family using validated injected settings", async () => {
  class Settings extends Context.Service<Settings, Config.ConfigService<typeof settings.fields>>()("FamilySettings") {}
  let memory = 0, postgres = 0
  const repository = Groot.family("repository").as(Reader, Writer).providers(
    Groot.provide(Effect.sync(() => { memory++; return { read: () => "memory", write: () => "memory" } })).named("memory"),
    Groot.provide(Effect.sync(() => { postgres++; return { read: () => "postgres", write: () => "postgres" } })).named("postgres")
  ).select(Config.selector(Settings, "backend", "payments.storage.provider"))
  const module = Groot.module({ name: "payments", services: Groot.services(repository) })
  const run = (env: Record<string, string>) => Effect.scoped(Effect.gen(function* () {
    const store = yield* Config.make(settings, { directory: "/nonexistent", env })
    const context = yield* Layer.build(Layer.provide(module.layer, Layer.succeed(Settings, store.service)))
    assert.equal(Context.get(context, Reader), Context.get(context, Writer))
    return Context.get(context, Reader).read()
  }))
  assert.equal(await Effect.runPromise(run({})), "memory")
  await assert.rejects(Effect.runPromise(run({ GROOT_PAYMENTS__STORAGE__PROVIDER: "postgres" })))
  assert.equal(await Effect.runPromise(run({ GROOT_PAYMENTS__STORAGE__PROVIDER: "postgres", GROOT_POSTGRES__DSN: "postgres://ok" })), "postgres")
  assert.equal(memory, 1); assert.equal(postgres, 1)
})

test("all family selectors are checked before any earlier provider acquires", async () => {
  class Early extends Context.Service<Early, { value: number }>()("Early") {}
  class Settings extends Context.Service<Settings, Config.ConfigService<typeof choices.fields>>()("EarlySettings") {}
  const choices = Config.group("storage", { backend: Config.provider("provider", { values: ["memory", "ghost"], default: "ghost" }) })
  let started = 0
  const early = Groot.module({ name: "early", services: Groot.services(Groot.provide(Effect.sync(() => { started++; return { value: 1 } })).as(Early)) })
  const family = Groot.family("repository").as(Reader, Writer).providers(Groot.provide(Effect.succeed({ read: () => "memory", write: () => "memory" })).named("memory"))
  // The static types require every possible selector value to have a candidate;
  // this simulates an independently authored but incompatible schema.
  const select = Config.selector(Settings, "backend", "storage.provider") as Effect.Effect<"memory", Config.ConfigError, Settings>
  const later = Groot.module({ name: "later", services: Groot.services(family.select(select)) })
  const store = await Effect.runPromise(Config.make(choices, { directory: "/nonexistent", env: {} }))
  const graph = Layer.provide(Groot.layer(early, later), Layer.succeed(Settings, store.service))
  await assert.rejects(Effect.runPromise(Effect.scoped(Layer.build(graph))), /Unknown provider/)
  assert.equal(started, 0)
})

test("selector runs once per graph and its chosen candidate remains fixed", async () => {
  let calls = 0
  const picked: string[] = []
  const acquire = (value: string) => Effect.sync(() => { picked.push(value); return { read: () => value, write: () => value } })
  const selection = Effect.sync(() => ++calls === 1 ? "memory" as const : "postgres" as const)
  const repository = Groot.family("repository").as(Reader, Writer).providers(Groot.provide(acquire("memory")).named("memory"), Groot.provide(acquire("postgres")).named("postgres")).select(selection)
  const module = Groot.module({ name: "payments", services: Groot.services(repository) })
  const graph = Groot.layer(module)
  const one = Effect.scoped(Effect.flatMap(Layer.build(graph), context => Effect.succeed(Context.get(context, Reader).read())))
  const result = await Promise.all([Effect.runPromise(one), Effect.runPromise(one)])
  assert.deepEqual(result.sort(), ["memory", "postgres"])
  assert.equal(calls, 2)
  assert.deepEqual(picked.sort(), ["memory", "postgres"])
})

test("selected candidate configuration must be part of the validated schema", async () => {
  const selectorGroup = Config.group("payments", { backend: Config.provider("backend", { values: ["postgres"], default: "postgres" }) })
  const postgresGroup = Config.group("postgres", { dsn: Config.secret("dsn", { required: true, when: { key: "payments.backend", equals: "postgres" } }) })
  class Settings extends Context.Service<Settings, Config.ConfigService<typeof selectorGroup.fields>>()("CandidateSettings") {}
  let acquired = 0
  const family = Groot.family("repository").as(Reader, Writer).providers(Groot.provide(Effect.sync(() => { acquired++; return {read: () => "", write: () => ""} })).named("postgres").config(postgresGroup)).select(Config.selector(Settings, "backend", "payments.backend"))
  const store = await Effect.runPromise(Config.make(selectorGroup, { directory: "/nonexistent", env: {} }))
  await assert.rejects(Effect.runPromise(Effect.scoped(Layer.build(Layer.provide(family.layer, Layer.succeed(Settings, store.service))))), /candidate configuration not in startup schema/)
  assert.equal(acquired, 0)
})
