import { Context, Effect, Exit } from "effect"

export interface Credentials { readonly bearer: string; readonly requestedWorkspace: string; readonly transport: "http" | "mcp" | "mcp-stdio"; readonly peer: string; readonly proxied: boolean }
export interface Principal { readonly subject: string; readonly workspace: string }
export interface Policy { readonly authenticate: (credentials: Credentials) => Effect.Effect<Principal, unknown>; readonly authorize: (principal: Principal, operation: string) => Effect.Effect<boolean, unknown> }
export class Unauthenticated extends Error { override readonly name = "Unauthenticated" }
export class Current extends Context.Service<Current, Principal>()("groot/Principal") {}
export type Decision = { readonly allowed: true; readonly principal: Principal } | { readonly allowed: false; readonly status: 401 | 403 | 503; readonly code: string; readonly message: string }
const deny = (status: 401 | 403 | 503): Decision => status === 401 ? { allowed: false, status, code: "groot.unauthenticated", message: "Authentication required" } : status === 403 ? { allowed: false, status, code: "groot.forbidden", message: "Access denied" } : { allowed: false, status, code: "groot.access_unavailable", message: "Access verification unavailable" }
/** Authenticate and authorize without exposing callback failures or input metadata. */
export function check(policy: Policy, credentials: Credentials, operations: readonly string[]): Effect.Effect<Decision> {
  return Effect.gen(function* () {
    const authenticated = yield* Effect.exit(Effect.suspend(() => policy.authenticate(credentials)))
    if (Exit.isFailure(authenticated)) {
      const cause = authenticated.cause.reasons.find(reason => reason._tag === "Fail")
      return deny(cause && cause.error instanceof Unauthenticated ? 401 : 503)
    }
    const principal = authenticated.value
    if (!principal || typeof principal.subject !== "string" || !principal.subject || typeof principal.workspace !== "string") return deny(401)
    for (const operation of [...new Set(operations)]) {
      const allowed = yield* Effect.exit(Effect.suspend(() => policy.authorize(principal, operation)))
      if (Exit.isFailure(allowed)) return deny(503)
      if (allowed.value !== true) return deny(403)
    }
    return { allowed: true, principal: Object.freeze({ subject: principal.subject, workspace: principal.workspace }) } as const
  })
}

export function authorize(policy: Policy, principal: Principal, operations: readonly string[]): Effect.Effect<Decision> {
  return Effect.gen(function* () {
    for (const operation of [...new Set(operations)]) {
      const result = yield* Effect.exit(Effect.suspend(() => policy.authorize(principal, operation)))
      if (Exit.isFailure(result)) return deny(503)
      if (result.value !== true) return deny(403)
    }
    return { allowed: true, principal } as const
  })
}

export interface Limits { readonly bodyBytes?: number; readonly concurrent?: number; readonly requestTimeoutMs?: number; readonly readyTimeoutMs?: number; readonly drainTimeoutMs?: number }
export type ReadyCheck = Effect.Effect<void, unknown>
