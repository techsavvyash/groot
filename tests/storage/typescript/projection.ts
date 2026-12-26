import * as Effect from "effect/Effect"
import type { SqlClient } from "effect/sql"
import { consume } from "../../../runtimes/typescript-storage/src/index.ts"
import type { Event } from "../../../runtimes/typescript-storage/src/index.ts"

export function projectInventory(sql: SqlClient.SqlClient, event: Event) {
  return consume(sql, "inventory.projection.v1", event, value => Effect.gen(function* () {
    const record = value.payload as { sku?: unknown; available?: unknown; version?: unknown }
    if (value.type !== "inventory.reserved" || value.version !== 1 || typeof record.sku !== "string" ||
      typeof record.available !== "number" || !Number.isSafeInteger(record.available) || record.available < 0 ||
      typeof record.version !== "number" || !Number.isSafeInteger(record.version) || record.version < 1)
      return yield* Effect.fail(new Error("Invalid inventory projection event"))
    yield* sql`
      INSERT INTO inventory_projection(workspace,sku,available,version)
      VALUES (${value.workspace},${record.sku},${record.available},${record.version})
      ON CONFLICT (workspace,sku) DO UPDATE SET available=EXCLUDED.available,version=EXCLUDED.version,
        refreshed_at=statement_timestamp()
      WHERE EXCLUDED.version > inventory_projection.version
    `
  }))
}
