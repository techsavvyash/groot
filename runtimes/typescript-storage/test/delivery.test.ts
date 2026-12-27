import assert from "node:assert/strict"
import { randomBytes } from "node:crypto"
import { readFileSync, statSync } from "node:fs"
import path from "node:path"
import { test } from "node:test"
import * as Cause from "effect/Cause"
import * as DateTime from "effect/DateTime"
import * as Effect from "effect/Effect"
import * as Result from "effect/Result"
import { PgClient } from "@effect/sql-pg"
import { consume, enqueue, LeaseLost, NotReplayable, outbox, relayOnce, transaction, TransactionEnded, UncertainEffect } from "../src/index.ts"
import { projectInventory } from "../../../tests/storage/typescript/projection.ts"
import { fromDSN } from "../../../tests/storage/typescript/postgres.ts"

const dsn = process.env.GROOT_TEST_POSTGRES

test("enqueue rejects invalid timestamps and misspelled options before any SQL", () => {
  const event = { id: "invalid", workspace: "north", type: "reminder", version: 1, payload: {} }
  const invalidTimes = [new Date(NaN), new Date("0000-01-01T00:00:00Z"), new Date("+010000-01-01T00:00:00Z"), null, "tomorrow"]
  for (const options of [...invalidTimes.map(deliverAfter => ({ deliverAfter })), { deliveryAfter: new Date() }, new Date(), null]) {
    // Exercise the untyped JavaScript entry point without an available driver.
    const result = Effect.runSync(Effect.result(enqueue(undefined as never, event, options as never)))
    assert.ok(Result.isFailure(result) && result.failure.message.includes("deliverAfter"))
  }
})

test("PostgreSQL delivery fences leases, audits reconciliation and consumes exactly once locally", { skip: !dsn }, async () => {
  assert.ok(dsn)
  const url = new URL(dsn)
  const host = url.searchParams.get("host") ?? ""
  assert.equal(url.username, "groot_test")
  assert.ok(path.isAbsolute(host) && statSync(host).isDirectory() && (statSync(host).mode & 0o077) === 0)
  const schema = "deliver_" + randomBytes(8).toString("hex")
  const setup = Effect.gen(function* () {
    const sql = yield* PgClient.PgClient
    const [status] = yield* sql<{ isolated: boolean }>`SELECT inet_server_addr() IS NULL AND current_setting('listen_addresses') = '' AS isolated`
    assert.equal(status?.isolated, true)
    yield* sql.unsafe(`CREATE SCHEMA ${schema}`)
  })
  await Effect.runPromise(Effect.provide(setup, fromDSN(dsn)))
  url.searchParams.set("options", `-c search_path=${schema}`)
  try {
    const migration = readFileSync(new URL("../../go/storage/postgres.sql", import.meta.url), "utf8") +
      readFileSync(new URL("../../../tests/storage/migrations/001_inventory.sql", import.meta.url), "utf8")
    await Effect.runPromise(Effect.provide(Effect.gen(function* () {
      const sql = yield* PgClient.PgClient
      for (const statement of migration.split(";").map(value => value.trim()).filter(Boolean)) yield* sql.unsafe(statement)
      yield* sql`CREATE TABLE projection (id text PRIMARY KEY)`
      const unit = transaction(sql, (connection, guard) => ({
        write: (id: string) => guard(connection`INSERT INTO projection(id) VALUES (${id})`),
      }))
      const escaped = yield* unit(Effect.succeed)
      const late = yield* Effect.result(escaped.write("outside"))
      assert.ok(Result.isFailure(late) && late.failure instanceof TransactionEnded)
      const queue = outbox(sql)
      const first = { id: "item-1", workspace: "north", type: "inventory.reserved", version: 1, payload: { sku: "red" } }
      const second = { ...first, id: "item-2" }
      // A rollback must discard the schedule together with the event. Snapshot
      // native Dates so a mutation before the Effect is run cannot send it early.
      const scheduled = { ...first, id: "scheduled" }
      const instant = new Date("2099-05-01T12:00:00.654+05:30")
      const expected = instant.toISOString()
      const schedule = enqueue(sql, scheduled, { deliverAfter: instant })
      instant.setTime(0)
      const aborted = yield* Effect.result(sql.withTransaction(Effect.andThen(schedule, Effect.fail(new Error("abort")))))
      assert.ok(Result.isFailure(aborted))
      yield* sql.withTransaction(schedule)
      yield* enqueue(sql, { ...first, id: "past" }, { deliverAfter: DateTime.makeUnsafe(0) })
      const early = yield* queue.claim(10, 10_000)
      assert.deepEqual(early.map(lease => lease.event.id), ["past"])
      yield* queue.acknowledge(early[0]!)
      const replay = yield* Effect.result(queue.replay(scheduled.id, "operator", "probe"))
      assert.ok(Result.isFailure(replay) && replay.failure instanceof NotReplayable)
      const [saved] = yield* sql`
        SELECT available_at=${expected}::timestamptz AS exact, attempts, lease_token IS NULL AND lease_until IS NULL AS untouched
        FROM groot_outbox WHERE event_id=${scheduled.id}`
      assert.deepEqual(saved, { exact: true, attempts: 0, untouched: true })
      yield* sql`UPDATE groot_outbox SET available_at=statement_timestamp() WHERE event_id=${scheduled.id}`
      const [ready] = yield* outbox(sql).claim(1, 10_000)
      assert.ok(ready)
      assert.equal(ready.attempts, 1)
      assert.deepEqual(ready.event, scheduled)
      yield* queue.fail(ready, { code: "delivery.retry", quarantine: false, delayMilliseconds: 3_600_000 })
      assert.deepEqual(yield* queue.claim(1, 10_000), [])

      yield* enqueue(sql, first)
      const [expired] = yield* queue.claim(1, 10_000)
      assert.ok(expired)
      yield* sql`UPDATE groot_outbox SET lease_until=statement_timestamp() WHERE event_id=${first.id}`
      const [actual] = yield* queue.claim(1, 10_000)
      assert.ok(actual)
      assert.notEqual(actual.token, expired.token)
      const stale = yield* Effect.result(queue.acknowledge(expired))
      assert.ok(Result.isFailure(stale) && stale.failure instanceof LeaseLost)
      yield* queue.fail(actual, { code: "delivery.uncertain", quarantine: true })
      const refused = yield* Effect.result(queue.replay(first.id, "operator", "probe"))
      assert.ok(Result.isFailure(refused) && refused.failure instanceof NotReplayable)
      yield* queue.reconcile(first.id, "operator", "verified receipt", "confirmed-applied")
      assert.deepEqual(yield* queue.claim(1, 10_000), [])

      yield* enqueue(sql, second)
      const settings = { queue, batchSize: 1, leaseMilliseconds: 5000, retry: { baseMilliseconds: 1, maxMilliseconds: 100, maxAttempts: 3 } }
      const uncertain = yield* relayOnce(settings, () => Effect.fail(new UncertainEffect()))
      assert.equal(uncertain.quarantined, 1)
      yield* queue.reconcile(second.id, "operator", "verified missing receipt", "confirmed-not-applied")
      const apply = (event: typeof second) => Effect.asVoid(sql`INSERT INTO projection(id) VALUES (${event.id})`)
      const rollback = yield* Effect.result(consume(sql, "projection", second, () => Effect.fail(new Error("rollback"))))
      assert.ok(Result.isFailure(rollback))
      const success = yield* relayOnce(settings, event => {
        assert.deepEqual(event, second)
        return Effect.asVoid(consume(sql, "projection", event, received => Effect.asVoid(sql`INSERT INTO projection(id) VALUES (${received.id})`)))
      })
      assert.equal(success.published, 1)
      assert.equal(yield* consume(sql, "projection", second, () => apply(second)), false)
      const [audit] = yield* sql<{ decisions: number; replays: number }>`
        SELECT (SELECT count(*)::int FROM groot_reconciliation_audit) AS decisions,
          (SELECT count(*)::int FROM groot_replay_audit) AS replays`
      assert.deepEqual(audit, { decisions: 2, replays: 1 })
      const slow = { ...second, id: "slow-deadline" }
      yield* enqueue(sql, slow)
      const slowSettings = { ...settings, leaseMilliseconds: 2000 }
      const deadline = yield* relayOnce(slowSettings, () => Effect.uninterruptible(Effect.sleep(2300)))
      assert.equal(deadline.quarantined, 1)
      assert.equal(deadline.leaseLost, 0)
      assert.equal(deadline.retrying, 0)
      const assertUncertain = (id: string) => Effect.gen(function* () {
        const [decision] = yield* sql`
          SELECT failure_code,quarantined_at IS NOT NULL AS quarantined,lease_token IS NULL AS released
          FROM groot_outbox WHERE event_id=${id}`
        assert.deepEqual(decision, { failure_code: "delivery.uncertain", quarantined: true, released: true })
        assert.deepEqual(yield* queue.claim(1, 2000), [])
      })
      yield* assertUncertain(slow.id)
      const downstream = { ...second, id: "downstream-deadline" }
      yield* enqueue(sql, downstream)
      const downstreamReport = yield* relayOnce(slowSettings, () => Effect.fail(new Cause.TimeoutError()))
      assert.equal(downstreamReport.quarantined, 1)
      yield* assertUncertain(downstream.id)
      const projection = (version: number, available: number) => ({
        ...second, id: "projected-" + version, payload: { sku: "red", available, version },
      })
      assert.equal(yield* projectInventory(sql, projection(2, 5)), true)
      assert.equal(yield* projectInventory(sql, projection(1, 7)), true)
      assert.equal(yield* projectInventory(sql, projection(2, 5)), false)
      const [stock] = yield* sql`SELECT available,version::int AS version FROM inventory_projection WHERE workspace='north' AND sku='red'`
      assert.deepEqual(stock, { available: 5, version: 2 })
    }), fromDSN(url.toString())))
  } finally {
    await Effect.runPromise(Effect.provide(Effect.gen(function* () {
      const sql = yield* PgClient.PgClient
      yield* sql.unsafe(`DROP SCHEMA ${schema} CASCADE`)
    }), fromDSN(dsn)))
  }
})
