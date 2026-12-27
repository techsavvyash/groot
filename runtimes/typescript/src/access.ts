import { Cause, Context, Effect, Exit, Scope } from "effect"

export interface Credentials { readonly bearer: string; readonly requestedWorkspace: string; readonly transport: "http" | "mcp" | "mcp-stdio"; readonly peer: string; readonly proxied: boolean }
export interface Principal { readonly subject: string; readonly workspace: string }
export interface Policy { readonly authenticate: (credentials: Credentials) => Effect.Effect<Principal, unknown>; readonly authorize: (principal: Principal, operation: string) => Effect.Effect<boolean, unknown> }
export class Unauthenticated extends Error { override readonly name = "Unauthenticated" }
class Forbidden extends Error { override readonly name = "Forbidden" }
export class Current extends Context.Service<Current, Principal>()("groot/Principal") {}
export type Decision = { readonly allowed: true; readonly principal: Principal } | { readonly allowed: false; readonly status: 401 | 403 | 503; readonly code: string; readonly message: string }
const deny = (status: 401 | 403 | 503): Decision => status === 401 ? { allowed: false, status, code: "groot.unauthenticated", message: "Authentication required" } : status === 403 ? { allowed: false, status, code: "groot.forbidden", message: "Access denied" } : { allowed: false, status, code: "groot.access_unavailable", message: "Access verification unavailable" }
const snapshots = new WeakMap<Policy, (original: Principal, snapshot: Principal) => void>()
/** Whether MCP sessions must remain bound to the authenticated credential. */
export function bindsSessionCredential(policy: Policy): boolean { return snapshots.has(policy) }
function failureStatus(error: unknown): 401 | 403 | 503 {
  return error instanceof Unauthenticated ? 401 : error instanceof Forbidden ? 403 : 503
}
/** Authenticate and authorize without exposing callback failures or input metadata. */
export function check(policy: Policy, credentials: Credentials, operations: readonly string[]): Effect.Effect<Decision> {
  return Effect.gen(function* () {
    const authenticated = yield* Effect.exit(Effect.suspend(() => policy.authenticate(credentials)))
    if (Exit.isFailure(authenticated)) {
      if (Cause.hasInterruptsOnly(authenticated.cause)) return yield* Effect.interrupt
      const cause = authenticated.cause.reasons.find(reason => reason._tag === "Fail")
      return deny(failureStatus(cause?.error))
    }
    const principal = authenticated.value
    if (!principal || typeof principal.subject !== "string" || !principal.subject || typeof principal.workspace !== "string") return deny(401)
    for (const operation of [...new Set(operations)]) {
      const allowed = yield* Effect.exit(Effect.suspend(() => policy.authorize(principal, operation)))
      if (Exit.isFailure(allowed)) {
        if (Cause.hasInterruptsOnly(allowed.cause)) return yield* Effect.interrupt
        const failure = allowed.cause.reasons.find(reason => reason._tag === "Fail")
        return deny(snapshots.has(policy) ? failureStatus(failure?.error) : 503)
      }
      if (allowed.value !== true) return deny(403)
    }
    const snapshot = Object.freeze({ subject: principal.subject, workspace: principal.workspace })
    snapshots.get(policy)?.(principal, snapshot)
    return { allowed: true, principal: snapshot } as const
  })
}

export function authorize(policy: Policy, principal: Principal, operations: readonly string[]): Effect.Effect<Decision> {
  return Effect.gen(function* () {
    for (const operation of [...new Set(operations)]) {
      const result = yield* Effect.exit(Effect.suspend(() => policy.authorize(principal, operation)))
      if (Exit.isFailure(result)) {
        if (Cause.hasInterruptsOnly(result.cause)) return yield* Effect.interrupt
        const failure = result.cause.reasons.find(reason => reason._tag === "Fail")
        return deny(snapshots.has(policy) ? failureStatus(failure?.error) : 503)
      }
      if (result.value !== true) return deny(403)
    }
    return { allowed: true, principal } as const
  })
}

export interface Limits { readonly bodyBytes?: number; readonly concurrent?: number; readonly requestTimeoutMs?: number; readonly readyTimeoutMs?: number; readonly drainTimeoutMs?: number }
export type ReadyCheck = Effect.Effect<void, unknown>

type HeimdallActor = { readonly subject: string; readonly clientId?: string | undefined; readonly issuer?: string | undefined }

const scopedPolicy = Symbol("groot/ScopedAccessPolicy")
export interface ScopedPolicy { readonly [scopedPolicy]: true }
const acquisitions = new WeakMap<ScopedPolicy, Effect.Effect<Policy, Error, Scope.Scope>>()

/** Resolve the declared access policy once in the running host's scope. */
export function acquire(policy: Policy | ScopedPolicy | undefined): Effect.Effect<Policy | undefined, Error, Scope.Scope> {
  if (policy === undefined) return Effect.succeed(undefined)
  return Effect.gen(function* () {
    const acquisition = acquisitions.get(policy as ScopedPolicy)
    const resolved = acquisition ? yield* acquisition : policy
    if (!resolved || typeof resolved !== "object" || !("authenticate" in resolved) || typeof resolved.authenticate !== "function" ||
        typeof resolved.authorize !== "function") return yield* Effect.fail(new Error("invalid access policy"))
    return resolved
  })
}

/** The Promise boundary is compatible with Heimdall without importing its Effect runtime. */
export interface HeimdallBackend<Actor extends HeimdallActor> {
  authenticate(handle: string, options: { readonly signal: AbortSignal; readonly clientId: string }): Promise<Actor>
  tenant(workspace: string): { require(actor: Actor, permission: string, options: { readonly signal: AbortSignal }): Promise<void> }
}
export interface HeimdallClient<Actor extends HeimdallActor> {
  readonly authenticate?: ((credential: { readonly clientId: string; readonly handle: string }, options: { readonly signal: AbortSignal; readonly activity: false }) => Promise<Actor>) | undefined
  tenant(workspace: string): { require(actor: Actor, permission: string, options: { readonly signal: AbortSignal }): Promise<void> }
}
export interface HeimdallEffectClient<Actor extends HeimdallActor> {
  readonly authenticate?: ((credential: { readonly clientId: string; readonly handle: string }, options: { readonly activity: false }) => Effect.Effect<Actor, unknown>) | undefined
  tenant(workspace: string): Effect.Effect<{ require(actor: Actor, permission: string): Effect.Effect<void, unknown> }, unknown>
}
export interface HeimdallOptions {
  readonly clientId: string
  readonly mcpClientId?: string
  readonly workspace: string
  readonly permissions: Readonly<Record<string, string>>
  readonly stdioSession?: Effect.Effect<string, unknown>
}

function heimdallFailure(error: unknown): Error {
  if (error && typeof error === "object" && "code" in error) {
    if (error.code === "unauthenticated") return new Unauthenticated()
    if (error.code === "forbidden") return new Forbidden()
  }
  return new Error("Access verification unavailable")
}

/** Bind a production Heimdall client to explicit Groot operation permissions. */
export function heimdall<Actor extends HeimdallActor>(client: HeimdallClient<Actor>, options: HeimdallOptions): Policy {
  if (!client || typeof client.authenticate !== "function" || typeof client.tenant !== "function") throw new Error("Heimdall access requires a bound SDK client")
  const authenticate = client.authenticate.bind(client)
  return heimdallWithBackend({
    authenticate: (handle, call) => authenticate({ clientId: call.clientId, handle }, { signal: call.signal, activity: false }),
    tenant: workspace => client.tenant(workspace),
  }, options)
}

/** Bind the official Heimdall test backend, or another deferred Promise backend. */
export function heimdallWithBackend<Actor extends HeimdallActor>(backend: HeimdallBackend<Actor>, options: HeimdallOptions): Policy {
  if (!backend || typeof backend.authenticate !== "function" || typeof backend.tenant !== "function") throw new Error("Heimdall access requires authentication and workspace authorization")
  return makeHeimdallPolicy({
    authenticate: (handle, clientId) => Effect.tryPromise({ try: signal => backend.authenticate(handle, { signal, clientId }), catch: error => error }),
    require: (workspace, actor, permission) => Effect.tryPromise({ try: signal => backend.tenant(workspace).require(actor, permission, { signal }), catch: error => error }),
  }, validateHeimdallOptions(options))
}

/** Acquire the native Heimdall Effect client inside a running host's scope. */
export function heimdallEffect<Actor extends HeimdallActor>(client: Effect.Effect<HeimdallEffectClient<Actor>, unknown, Scope.Scope>, options: HeimdallOptions): ScopedPolicy {
  if (!Effect.isEffect(client)) throw new Error("Heimdall access requires a scoped SDK effect")
  const settings = validateHeimdallOptions(options)
  const policy: ScopedPolicy = Object.freeze({ [scopedPolicy]: true as const })
  const acquisition = Effect.gen(function* () {
    const sdkScope = yield* Scope.make()
    yield* Effect.addFinalizer(exit => Scope.close(sdkScope, exit).pipe(
      Effect.catchCause(cause => Cause.hasInterruptsOnly(cause)
        ? Effect.interrupt
        : Effect.die(new Error("Heimdall access cleanup failed"))),
    ))
    const sdk = yield* Effect.provideService(client, Scope.Scope, sdkScope)
    if (!sdk || typeof sdk.authenticate !== "function" || typeof sdk.tenant !== "function")
      return yield* Effect.fail(new Error("invalid Heimdall SDK client"))
    const authenticate = sdk.authenticate.bind(sdk)
    const tenant = yield* sdk.tenant(settings.workspace)
    if (!tenant || typeof tenant.require !== "function")
      return yield* Effect.fail(new Error("invalid Heimdall SDK tenant"))
    return makeHeimdallPolicy({
      authenticate: (handle, clientId) => authenticate({ handle, clientId }, { activity: false }),
      require: (_, actor, permission) => tenant.require(actor, permission),
    }, settings)
  }).pipe(Effect.catchCause(cause => Cause.hasInterruptsOnly(cause)
    ? Effect.interrupt
    : Effect.fail(new Error("Heimdall access initialization failed"))))
  acquisitions.set(policy, acquisition)
  return policy
}

function validateHeimdallOptions(options: HeimdallOptions) {
  const clientIdPattern = /^[A-Za-z0-9_-]+(?:@[A-Za-z0-9_-]+)?$/
  const workspacePattern = /^[A-Za-z0-9_-]{1,128}$/
  const operationId = /^operation:[A-Za-z0-9_-]+(?:\/[A-Za-z0-9_.-]+)+$/
  const permissionId = /^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$/
  if (!options || typeof options.clientId !== "string" || options.clientId.length > 128 || !clientIdPattern.test(options.clientId) ||
      options.mcpClientId !== undefined && (typeof options.mcpClientId !== "string" || options.mcpClientId.length > 128 || !clientIdPattern.test(options.mcpClientId)) ||
      typeof options.workspace !== "string" || !workspacePattern.test(options.workspace) ||
      !options.permissions || typeof options.permissions !== "object" || Array.isArray(options.permissions) ||
      options.stdioSession !== undefined && !Effect.isEffect(options.stdioSession)) throw new Error("invalid Heimdall access options")
  const { clientId, workspace, stdioSession } = options
  const mcpClientId = options.mcpClientId ?? clientId
  const permissions: Record<string, string> = Object.create(null)
  for (const [operation, permission] of Object.entries(options.permissions)) {
    if (operation.length > 160 || !operationId.test(operation) || typeof permission !== "string" || permission.length > 128 || !permissionId.test(permission)) throw new Error("invalid Heimdall access options")
    permissions[operation] = permission
  }
  return { clientId, mcpClientId, workspace, stdioSession, permissions: Object.freeze(permissions) }
}

function heimdallCall<A>(call: () => Effect.Effect<A, unknown>): Effect.Effect<A, Error> {
  return Effect.suspend(call).pipe(Effect.catchCause(cause => Cause.hasInterruptsOnly(cause)
    ? Effect.interrupt
    : Effect.fail(heimdallFailure(cause.reasons.find(reason => reason._tag === "Fail")?.error))))
}

function makeHeimdallPolicy<Actor extends HeimdallActor>(backend: {
  authenticate(handle: string, clientId: string): Effect.Effect<Actor, unknown>
  require(workspace: string, actor: Actor, permission: string): Effect.Effect<void, unknown>
}, { clientId, mcpClientId, workspace, stdioSession, permissions }: ReturnType<typeof validateHeimdallOptions>): Policy {
  const handlePattern = /^[A-Za-z0-9_-]{1,128}$/
  const actors = new WeakMap<Principal, Actor>()
  const policy: Policy = Object.freeze({
    authenticate: (credentials: Credentials) => Effect.gen(function* () {
      let handle = credentials.bearer
      if (credentials.transport === "mcp-stdio") {
        if (!stdioSession || handle !== "") return yield* Effect.fail(new Unauthenticated())
        handle = yield* heimdallCall(() => stdioSession)
      }
      if (typeof handle !== "string" || !handlePattern.test(handle)) return yield* Effect.fail(new Unauthenticated())
      if (credentials.requestedWorkspace && credentials.requestedWorkspace !== workspace) return yield* Effect.fail(new Forbidden())
      const selectedClientId = credentials.transport === "mcp" || credentials.transport === "mcp-stdio" ? mcpClientId : clientId
      const actor = yield* heimdallCall(() => backend.authenticate(handle, selectedClientId))
      if (!actor || typeof actor !== "object") return yield* Effect.fail(new Unauthenticated())
      const issuer = actor.issuer, subject = actor.subject, actorClientId = actor.clientId
      if (typeof issuer !== "string" || !issuer || issuer.length > 2048 || issuer.trim() !== issuer || /[\u0000-\u001f\u007f]/.test(issuer) ||
          typeof subject !== "string" || !subject || subject.length > 1024 || subject.trim() !== subject || /[\u0000-\u001f\u007f]/.test(subject)) return yield* Effect.fail(new Unauthenticated())
      if (actorClientId !== selectedClientId) return yield* Effect.fail(new Forbidden())
      const principal = Object.freeze({ subject, workspace })
      actors.set(principal, actor)
      return principal
    }),
    authorize: (principal: Principal, operation: string) => Effect.gen(function* () {
      const actor = actors.get(principal)
      if (!actor) return yield* Effect.fail(new Unauthenticated())
      if (!Object.hasOwn(permissions, operation)) return false
      const permission = permissions[operation]!
      yield* heimdallCall(() => backend.require(workspace, actor, permission))
      return true
    }),
  })
  snapshots.set(policy, (original, snapshot) => {
    const actor = actors.get(original)
    if (actor) actors.set(snapshot, actor)
  })
  return policy
}
