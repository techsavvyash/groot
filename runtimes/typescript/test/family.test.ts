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
