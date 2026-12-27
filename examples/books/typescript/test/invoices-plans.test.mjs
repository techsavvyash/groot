import { test } from "node:test"
import assert from "node:assert/strict"
import { Effect, Exit } from "effect"
import { PlanStore } from "../dist/modules/invoices/ports/outbound/plan-store.js"
import { PlansService } from "../dist/modules/invoices/app/plans.js"
import { Memory } from "../dist/modules/invoices/adapters/outbound/memory.js"
test("returns isolated counts and distributes remainders", async () => {
  const store = await Effect.runPromise(Memory),
    plans = await Effect.runPromise(
      Effect.provideService(PlansService, PlanStore, store),
    )
  const first = await Effect.runPromise(plans.counts())
  first.push(9)
  assert.deepEqual(await Effect.runPromise(plans.counts()), [1, 3])
  assert.deepEqual(await Effect.runPromise(plans.split(100, 3)), [34, 33, 33])
  for (const [total, count] of [
    [100, 2],
    [2, 3],
  ])
    assert.equal(
      Exit.isFailure(await Effect.runPromiseExit(plans.split(total, count))),
      true,
    )
  const broken = await Effect.runPromise(
    Effect.provideService(PlansService, PlanStore, {
      counts: () => Effect.fail(new Error("private database detail")),
    }),
  )
  assert.equal(
    (await Effect.runPromise(Effect.flip(broken.split(2, 3))))._tag,
    "PlanUnavailable",
  )
  assert.equal(
    (await Effect.runPromise(Effect.flip(broken.split(100, 121))))._tag,
    "PlanUnavailable",
  )
  assert.equal(
    (await Effect.runPromise(Effect.flip(broken.split(100, 3))))._tag,
    "PlanStoreUnavailable",
  )
  const failure = await Effect.runPromiseExit(broken.counts())
  assert.equal(Exit.isFailure(failure), true)
  assert.doesNotMatch(JSON.stringify(failure), /private database detail/)
})

test("module shares one plans instance between the two ports", async () => {
  const { Context, Layer } = await import("effect")
  const { Groot, Config } = await import("@groot/typescript-runtime")
  const { Module } = await import("../dist/modules/invoices/module.js")
  const { PlanLister } = await import(
    "../dist/modules/invoices/ports/inbound/plan-lister.js"
  )
  const { PlanSplitter } = await import(
    "../dist/modules/invoices/ports/inbound/plan-splitter.js"
  )
  const { Plans } = await import(
    "../dist/modules/invoices/ports/inbound/plans.js"
  )
  const { Schema, Settings } = await import("../dist/settings.js")
  await Effect.runPromise(
    Effect.scoped(
      Effect.gen(function* () {
        const store = yield* Config.make(Schema, {
          directory: "/nonexistent",
          env: {},
        })
        const context = yield* Layer.build(
          Layer.provide(
            Groot.reachable(
              [Module],
              [PlanLister, PlanSplitter],
              [{ provider: Plans, requires: [PlanStore] }],
            ),
            Layer.succeed(Settings, store.service),
          ),
        )
        assert.equal(
          Context.get(context, PlanLister),
          Context.get(context, PlanSplitter),
        )
      }),
    ),
  )
})
