import { randomUUID } from "node:crypto"
import * as DateTime from "effect/DateTime"
import * as Effect from "effect/Effect"
import * as Option from "effect/Option"
import type { SqlClient } from "effect/sql"

export interface Event {
  readonly id: string
  readonly workspace: string
  readonly type: string
  readonly version: number
  readonly payload: object
}
export interface Lease {
  readonly event: Event
  readonly token: string
  readonly attempts: number
}
export interface DeliveryFailure {
  readonly code: string
  readonly quarantine: boolean
  readonly delayMilliseconds?: number
}
export class LeaseLost extends Error {}
export class NotReplayable extends Error {}
export type Reconciliation = "confirmed-applied" | "confirmed-not-applied"

export interface EnqueueOptions {
  /** Earliest first claim. Omit or pass a past instant for immediate eligibility on commit. */
  readonly deliverAfter?: DateTime.DateTime | Date
}

function deliveryTime(options: EnqueueOptions): string | null | Error {
  if (!options || typeof options !== "object" || Array.isArray(options) || options instanceof Date ||
      DateTime.isDateTime(options) || Object.keys(options).some(key => key !== "deliverAfter"))
    return new Error("Outbox enqueue expects an options object with an optional deliverAfter")
  const at = options.deliverAfter
  if (at === undefined) return null
  const epoch = DateTime.isDateTime(at) ? DateTime.toEpochMillis(at) : at instanceof Date ? at.getTime() : NaN
  const instant = new Date(epoch)
  const year = instant.getUTCFullYear()
  if (!Number.isSafeInteger(epoch) || !(year >= 1 && year <= 9999))
    return new Error("Outbox deliverAfter must be a valid instant in UTC years 1 through 9999")
  return instant.toISOString()
}

/** Schedule the first claim in the caller's transaction without changing the event envelope. */
export function enqueue(sql: SqlClient.SqlClient, event: Event, options: EnqueueOptions = {}) {
  // Snapshot native Date values before returning the lazy Effect.
  const after = deliveryTime(options)
  return Effect.suspend(() => {
    if (after instanceof Error) return Effect.fail(after)
    if (!event.id.trim() || !event.workspace.trim() || !event.type.trim() ||
        !Number.isSafeInteger(event.version) || event.version < 1 ||
        !event.payload || Array.isArray(event.payload) || typeof event.payload !== "object")
      return Effect.fail(new Error("Invalid outbox envelope"))
    return Effect.asVoid(sql`
      INSERT INTO groot_outbox(event_id,workspace,event_type,event_version,payload,available_at)
      VALUES (${event.id},${event.workspace},${event.type},${event.version},${JSON.stringify(event.payload)}::jsonb,
              GREATEST(CURRENT_TIMESTAMP,${after}::timestamptz))
    `)
  })
}

interface LeaseRow {
  event_id: string
  workspace: string
  event_type: string
  event_version: number
  payload: object
  lease_token: string
  attempts: number
}
export function outbox(sql: SqlClient.SqlClient) {
  const acknowledge = (lease: Lease) => Effect.flatMap(sql<{ event_id: string }>`
    UPDATE groot_outbox
    SET published_at=statement_timestamp(),lease_token=NULL,lease_until=NULL,failure_code=NULL
    WHERE event_id=${lease.event.id} AND lease_token=${lease.token} AND lease_until>statement_timestamp()
      AND published_at IS NULL AND quarantined_at IS NULL
    RETURNING event_id
  `, rows => rows.length === 1 ? Effect.void : Effect.fail(new LeaseLost("Outbox lease is no longer current")))

  const fail = (lease: Lease, failure: DeliveryFailure) => {
    const delay = failure.delayMilliseconds ?? 0
    if (!/^[a-z][a-z0-9_.-]{0,63}$/.test(failure.code) || !Number.isSafeInteger(delay) || delay < 0)
      return Effect.fail(new Error("Invalid delivery failure classification"))
    return Effect.flatMap(sql<{ event_id: string }>`
      UPDATE groot_outbox
      SET quarantined_at=CASE WHEN ${failure.quarantine} THEN statement_timestamp() ELSE NULL END,
          available_at=CASE WHEN ${failure.quarantine} THEN available_at ELSE statement_timestamp() + ${delay}::bigint * interval '1 millisecond' END,
          failure_code=${failure.code},lease_token=NULL,lease_until=NULL
      WHERE event_id=${lease.event.id} AND lease_token=${lease.token} AND lease_until>statement_timestamp()
        AND published_at IS NULL AND quarantined_at IS NULL
      RETURNING event_id
    `, rows => rows.length === 1 ? Effect.void : Effect.fail(new LeaseLost("Outbox lease is no longer current")))
  }

  const claim = (limit: number, leaseMilliseconds: number) => Effect.gen(function* () {
    if (!Number.isInteger(limit) || limit < 1 || limit > 1000 || !Number.isSafeInteger(leaseMilliseconds) || leaseMilliseconds < 1)
      return yield* Effect.fail(new Error("Outbox claim requires a bounded batch and positive lease duration"))
    if (Option.isSome(yield* Effect.serviceOption(sql.transactionService)))
      return yield* Effect.fail(new Error("Outbox claim must commit before delivery can begin"))
    const token = randomUUID()
    return yield* Effect.map(sql<LeaseRow>`
      WITH due AS (
        SELECT event_id FROM groot_outbox
        WHERE published_at IS NULL AND quarantined_at IS NULL AND available_at<=statement_timestamp()
          AND (lease_until IS NULL OR lease_until<=statement_timestamp())
        ORDER BY available_at,created_at,event_id FOR UPDATE SKIP LOCKED LIMIT ${limit}
      ), leased AS (
        UPDATE groot_outbox AS item
        SET lease_token=${token} || ':' || item.event_id,
            lease_until=statement_timestamp() + ${leaseMilliseconds}::bigint * interval '1 millisecond',
            attempts=item.attempts+1
        FROM due WHERE item.event_id=due.event_id RETURNING item.*
      )
      SELECT event_id,workspace,event_type,event_version,payload,lease_token,attempts
      FROM leased ORDER BY available_at,created_at,event_id
    `, rows => rows.map((row): Lease => ({
      token: row.lease_token, attempts: row.attempts,
      event: { id: row.event_id, workspace: row.workspace, type: row.event_type, version: row.event_version, payload: row.payload },
    })))
  })

  const replayRecord = (event: string, actor: string, reason: string, attempts: number) => Effect.gen(function* () {
    yield* sql`INSERT INTO groot_replay_audit(event_id,actor,reason,previous_attempts)
      VALUES (${event},${actor},${reason},${attempts})`
    yield* sql`UPDATE groot_outbox SET attempts=0,available_at=statement_timestamp(),
      published_at=NULL,quarantined_at=NULL,failure_code=NULL WHERE event_id=${event}`
  })

  const replay = (event: string, actor: string, reason: string) => sql.withTransaction(Effect.gen(function* () {
    if (![event, actor, reason].every(value => value.trim())) return yield* Effect.fail(new Error("Replay requires event, actor and reason"))
    const [record] = yield* sql<{ attempts: number }>`
      SELECT attempts FROM groot_outbox WHERE event_id=${event}
      AND (published_at IS NOT NULL OR (quarantined_at IS NOT NULL AND failure_code IS DISTINCT FROM 'delivery.uncertain'))
      FOR UPDATE`
    const [audit] = yield* sql<{ confirmed: boolean }>`
      SELECT EXISTS (SELECT 1 FROM groot_reconciliation_audit WHERE event_id=${event} AND decision='confirmed-applied') AS confirmed`
    if (!record || audit?.confirmed) return yield* Effect.fail(new NotReplayable("Event is not eligible for replay"))
    yield* replayRecord(event, actor, reason, record.attempts)
  }))

  const reconcile = (event: string, actor: string, reason: string, decision: Reconciliation) => sql.withTransaction(Effect.gen(function* () {
    if (![event, actor, reason].every(value => value.trim()) || (decision !== "confirmed-applied" && decision !== "confirmed-not-applied"))
      return yield* Effect.fail(new Error("Reconciliation requires event, actor, reason and a confirmed outcome"))
    const [record] = yield* sql<{ attempts: number }>`
      SELECT attempts FROM groot_outbox WHERE event_id=${event}
      AND quarantined_at IS NOT NULL AND failure_code='delivery.uncertain' FOR UPDATE`
    if (!record) return yield* Effect.fail(new NotReplayable("Event is not eligible for reconciliation"))
    yield* sql`INSERT INTO groot_reconciliation_audit(event_id,actor,reason,decision) VALUES (${event},${actor},${reason},${decision})`
    if (decision === "confirmed-not-applied") return yield* replayRecord(event, actor, reason, record.attempts)
    yield* sql`UPDATE groot_outbox SET published_at=statement_timestamp(),quarantined_at=NULL,failure_code=NULL WHERE event_id=${event}`
  }))
  return { acknowledge, fail, claim, replay, reconcile }
}

/** Apply a projection once per consumer in the same transaction as its receipt. */
export function consume<E, R>(sql: SqlClient.SqlClient, consumer: string, event: Event, apply: (event: Event) => Effect.Effect<void, E, R>) {
  return sql.withTransaction(Effect.gen(function* () {
    if (!consumer.trim() || !event.id.trim()) return yield* Effect.fail(new Error("Inbox requires consumer and event identity"))
    const inserted = yield* sql`INSERT INTO groot_inbox(consumer,event_id) VALUES (${consumer},${event.id})
      ON CONFLICT (consumer,event_id) DO NOTHING RETURNING event_id`
    if (!inserted.length) return false
    yield* apply(event)
    return true
  }))
}
