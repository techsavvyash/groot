import * as Effect from "effect/Effect"
import * as Redacted from "effect/Redacted"
import { PgClient } from "@effect/sql-pg"
import type { SqlClient } from "effect/sql"
import { CommitUnknown, enqueue, transaction } from "../../../runtimes/typescript-storage/src/index.ts"
import { digest, Uncertain } from "./command.ts"
import type { Key, Ports, Unit } from "./command.ts"
import type { ReadPort } from "./read.ts"

function ports(sql: SqlClient.SqlClient): Ports {
  const scoped = (key: Key) => sql`workspace=${key[0]} AND actor=${key[1]} AND operation=${key[2]} AND retry_key=${key[3]}`
  return {
    lock(key) {
      const lock = Buffer.from(digest(["inventory-receipt-v1", ...key]), "hex").readBigInt64BE()
      return Effect.asVoid(sql`SELECT pg_advisory_xact_lock(${lock.toString()}::bigint)`)
    },
    receipt(key) {
      return Effect.map(sql<{ intent_hash: string; available: number; version: bigint; event_id: string }>`
        SELECT intent_hash,available,version,event_id FROM inventory_receipts WHERE ${scoped(key)}
      `, ([row]) => row && { hash: row.intent_hash, available: row.available, version: Number(row.version), eventId: row.event_id })
    },
    stock(workspace, sku) {
      return Effect.map(sql<{ available: number; version: bigint }>`
        SELECT available,version FROM inventory_stock WHERE workspace=${workspace} AND sku=${sku}
      `, ([row]) => row && { workspace, sku, available: row.available, version: Number(row.version) })
    },
    update(prior, units) {
      return Effect.map(sql<{ available: number; version: bigint }>`
        UPDATE inventory_stock SET available=available-${units}::integer,version=version+1
        WHERE workspace=${prior.workspace} AND sku=${prior.sku} AND version=${prior.version}::bigint AND available>=${units}::integer
        RETURNING available,version
      `, ([row]) => row && { ...prior, available: row.available, version: Number(row.version) })
    },
    appendReceipt(key, receipt) {
      return Effect.asVoid(sql`
        INSERT INTO inventory_receipts(workspace,actor,operation,retry_key,intent_hash,available,version,event_id)
        VALUES (${key[0]},${key[1]},${key[2]},${key[3]},${receipt.hash},${receipt.available},${receipt.version},${receipt.eventId})
      `)
    },
    appendAudit({ eventId, key, sku, units, version }) {
      return Effect.asVoid(sql`
        INSERT INTO inventory_audit(event_id,workspace,actor,operation,retry_key,sku,units,version)
        VALUES (${eventId},${key[0]},${key[1]},${key[2]},${key[3]},${sku},${units},${version})
      `)
    },
    appendEvent(event) {
      return enqueue(sql, event)
    },
  }
}

export function postgres(sql: SqlClient.SqlClient): Unit {
  const withTransaction = transaction(sql, (client, guard): Ports => {
    const bound = ports(client)
    return {
      lock: (...args) => guard(bound.lock(...args)),
      receipt: (...args) => guard(bound.receipt(...args)),
      stock: (...args) => guard(bound.stock(...args)),
      update: (...args) => guard(bound.update(...args)),
      appendReceipt: (...args) => guard(bound.appendReceipt(...args)),
      appendAudit: (...args) => guard(bound.appendAudit(...args)),
      appendEvent: (...args) => guard(bound.appendEvent(...args)),
    }
  })
  return { with: work => Effect.mapError(withTransaction(work), error => error instanceof CommitUnknown ? new Uncertain() : error) }
}

function postgresReader(sql: SqlClient.SqlClient): ReadPort {
  return {
    list(workspace, query) {
      const table = query.mode === "projected" ? "inventory_projection" : "inventory_stock"
      const prefix = query.prefix ?? ""
      return Effect.map(sql<{ sku: string; available: number; version: bigint }>`
        SELECT sku,available,version FROM ${sql(table)}
        WHERE workspace=${workspace} AND left(sku,length(${prefix}::text))=${prefix}
          AND sku COLLATE "C">${query.after ?? ""}
        ORDER BY sku COLLATE "C" LIMIT ${query.limit}
      `, rows => rows.map(row => ({ workspace, ...row, version: Number(row.version) })))
    },
  }
}

export const fromDSN = (dsn: string) => PgClient.layer({
  url: Redacted.make(dsn), maxConnections: 8, acquireTimeout: "3 seconds", connectTimeout: "3 seconds",
})

export const isolatedPostgres = Effect.gen(function* () {
  const sql = yield* PgClient.PgClient
  const rows = yield* sql<{ isolated: boolean }>`
    SELECT inet_server_addr() IS NULL AND current_setting('listen_addresses') = '' AS isolated
  `
  if (!rows[0]?.isolated) return yield* Effect.fail(new Error("Storage fixture requires an isolated Unix socket"))
  return { unit: postgres(sql), reader: postgresReader(sql) }
})
