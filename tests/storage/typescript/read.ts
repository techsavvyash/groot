import * as Effect from "effect/Effect"
import type { Stock } from "./command.ts"

export interface Criteria {
  mode: "strong" | "projected"
  prefix?: string
  after?: string
  limit: number
}
export interface ReadRequest {
  workspace: string
  actor: string
  authorized: boolean
  canReserve?: boolean
  query: Criteria
}
export interface ReadPort {
  list(workspace: string, query: Criteria): Effect.Effect<readonly Stock[], unknown>
}

export interface Fact {
  sku: string
  available: number
  version: number
  actions: readonly "reserve"[]
}

export type ReadOutcome =
  | { outcome: "ok"; mode: Criteria["mode"]; facts: readonly Fact[] }
  | { outcome: "forbidden" | "invalid" | "unavailable" }

const identifier = /^[a-zA-Z0-9_.-]{1,160}$/

export function readInventory(port: ReadPort, request: ReadRequest): Effect.Effect<ReadOutcome> {
  if (request.authorized !== true) return Effect.succeed({ outcome: "forbidden" })
  const query = request.query
  if (!query || ![request.workspace, request.actor].every(value => typeof value === "string" && identifier.test(value)) ||
      (query.mode !== "strong" && query.mode !== "projected") ||
      !Number.isSafeInteger(query.limit) || query.limit < 1 || query.limit > 100 ||
      [query.prefix ?? "", query.after ?? ""].some(value => typeof value !== "string" || value !== "" && !identifier.test(value)))
    return Effect.succeed({ outcome: "invalid" })
  return Effect.map(port.list(request.workspace, query), (rows): ReadOutcome => ({
    outcome: "ok", mode: query.mode,
    facts: rows.map(({ sku, available, version }) => ({
      sku, available, version, actions: request.canReserve === true && available > 0 ? ["reserve"] : [],
    })),
  })).pipe(Effect.catch(() => Effect.succeed({ outcome: "unavailable" as const })))
}
