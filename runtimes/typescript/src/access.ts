import { Cause, Context, Effect, Exit, Option, Scope } from "effect"
export { mcpIntrospector, type MCPIntrospection, type OAuthIdentity, type LinkedSession } from "./introspection.ts"
import { transportOptions, type TransportOptions } from "./access-http.ts"
export { sessionCookieHandle, setSessionCookie, type SessionCookie, type MCPResource } from "./access-http.ts"

/** An explicit exemption that cannot collide with a legal permission name. */
export const Public = "@public"
const permissionId = /^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$/
const settings = new WeakMap<Policy, { readonly transport: TransportOptions; readonly permissions: Readonly<Record<string, string>> }>()
export function transport(policy?: Policy): TransportOptions {
  return policy ? settings.get(policy)?.transport ?? {} : {}
}
export function isPublic(policy: Policy | undefined, operations: readonly string[]): boolean {
  const grants = policy && settings.get(policy)?.permissions
  return !!grants && operations.length > 0 && operations.every(id => grants[id] === Public)
}

export interface Credentials { readonly bearer: string; readonly requestedWorkspace: string; readonly transport: "http" | "mcp" | "mcp-stdio"; readonly peer: string; readonly proxied: boolean }
export interface Principal { readonly subject: string; readonly workspace: string }
export interface Policy { readonly authenticate: (credentials: Credentials) => Effect.Effect<Principal, unknown>; readonly authorize: (principal: Principal, operation: string) => Effect.Effect<boolean, unknown> }
export class Unauthenticated extends Error {
  override readonly name = "Unauthenticated"
  readonly code = "unauthenticated"
}
class Forbidden extends Error { override readonly name = "Forbidden" }
class InsufficientScope extends Forbidden {}
export class Current extends Context.Service<Current, Principal>()("groot/Principal") {}
export type Decision = { readonly allowed: true; readonly principal: Principal } | { readonly allowed: false; readonly status: 401 | 403 | 503; readonly code: string; readonly message: string; readonly insufficientScope?: true }
const deny = (status: 401 | 403 | 503): Decision => status === 401 ? { allowed: false, status, code: "groot.unauthenticated", message: "Authentication required" } : status === 403 ? { allowed: false, status, code: "groot.forbidden", message: "Access denied" } : { allowed: false, status, code: "groot.access_unavailable", message: "Access verification unavailable" }
const snapshots = new WeakMap<Policy, (original: Principal, snapshot: Principal) => void>()
/** Whether MCP sessions must remain bound to the authenticated credential. */
export function bindsSessionCredential(policy: Policy): boolean { return snapshots.has(policy) }
function failureStatus(error: unknown): 401 | 403 | 503 {
  return error instanceof Unauthenticated ? 401 : error instanceof Forbidden ? 403 : 503
}
function deniedOperation(policy: Policy, error: unknown): Decision {
  if (snapshots.has(policy) && error instanceof InsufficientScope)
    return { allowed:false, status:403, code:"groot.forbidden", message:"Access denied", insufficientScope:true }
  return deny(snapshots.has(policy) ? failureStatus(error) : 503)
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
        return deniedOperation(policy, failure?.error)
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
        return deniedOperation(policy, failure?.error)
      }
      if (result.value !== true) return deny(403)
    }
    return { allowed: true, principal } as const
  })
}

/** Omitted route fields inherit the service-wide budget. */
export interface RequestLimits {
  readonly bodyBytes?: number
  readonly requestTimeoutMs?: number
}

export interface Limits extends RequestLimits {
  readonly concurrent?: number
  readonly readyTimeoutMs?: number
  readonly drainTimeoutMs?: number
  /** Each key is an exact registered method and path template, e.g. POST /bills/:id/files. */
  readonly httpRoutes?: Readonly<Record<string, RequestLimits>> | undefined
}
export type ReadyCheck = Effect.Effect<void, unknown>

export type HeimdallActor = { readonly subject: string; readonly clientId?: string | undefined; readonly issuer?: string | undefined }

const bindings = new WeakMap<Principal, { readonly actor: HeimdallActor; readonly client: unknown }>()

/** Recover the issuing SDK and its original, client-bound principal in a handler.
 * Supply the types from the SDK you configured. No credential is exported. */
export function currentHeimdall<Actor extends HeimdallActor, Client = unknown>(): Effect.Effect<{
  readonly actor: Actor; readonly client: Client; readonly workspace: string
}, Unauthenticated> {
  return Effect.gen(function* () {
    const current = yield* Effect.serviceOption(Current)
    if (Option.isNone(current)) return yield* Effect.fail(new Unauthenticated())
    const binding = bindings.get(current.value)
    if (!binding) return yield* Effect.fail(new Unauthenticated())
    return { actor: binding.actor as Actor, client: binding.client as Client, workspace: current.value.workspace }
  })
}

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
/** Active external grant mapped to an explicitly linked Heimdall account.
 * Every protected permission also requires live workspace authorization. */
export interface MCPGrant {
  readonly sessionHandle: string
  readonly issuer: string
  readonly subject: string
  readonly workspace: string
  readonly permissions: readonly string[]
}

export interface HeimdallOptions extends TransportOptions {
  readonly clientId: string
  readonly mcpClientId?: string
  readonly workspace?: string
  readonly workspaceFromRequest?: boolean
  /** Verify this bearer for the exact resource and resolve its active grant on every request. */
  readonly verifyMcpToken?: (token: string, resource: string) => Effect.Effect<MCPGrant, unknown>
  readonly permissions: Readonly<Record<string, string>>
  readonly stdioSession?: Effect.Effect<string, unknown>
}

function heimdallFailure(error: unknown): Error {
  if (error instanceof Unauthenticated) return error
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
  return promisePolicy({
    authenticate: (handle, call) => authenticate({ clientId: call.clientId, handle }, { signal: call.signal, activity: false }),
    tenant: workspace => client.tenant(workspace),
  }, options, client)
}

/** Bind the official Heimdall test backend, or another deferred Promise backend. */
export function heimdallWithBackend<Actor extends HeimdallActor>(backend: HeimdallBackend<Actor>, options: HeimdallOptions): Policy {
  return promisePolicy(backend, options, backend)
}

function promisePolicy<Actor extends HeimdallActor>(backend: HeimdallBackend<Actor>, options: HeimdallOptions, issuer: unknown): Policy {
  if (!backend || typeof backend.authenticate !== "function" || typeof backend.tenant !== "function") throw new Error("Heimdall access requires authentication and workspace authorization")
  return makeHeimdallPolicy({
    authenticate: (handle, clientId) => Effect.tryPromise({ try: signal => backend.authenticate(handle, { signal, clientId }), catch: error => error }),
    require: (workspace, actor, permission) => Effect.tryPromise({ try: signal => backend.tenant(workspace).require(actor, permission, { signal }), catch: error => error }),
  }, validateHeimdallOptions(options), issuer)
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
    const tenant = settings.workspaceFromRequest ? undefined : yield* sdk.tenant(settings.workspace)
    if (!settings.workspaceFromRequest && (!tenant || typeof tenant.require !== "function"))
      return yield* Effect.fail(new Error("invalid Heimdall SDK tenant"))
    return makeHeimdallPolicy({
      authenticate: (handle, clientId) => authenticate({ handle, clientId }, { activity: false }),
      require: (workspace, actor, permission) => tenant ? tenant.require(actor, permission) :
        Effect.flatMap(sdk.tenant(workspace), scoped => scoped.require(actor, permission)),
    }, settings, sdk)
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
  if (!options || typeof options.clientId !== "string" || options.clientId.length > 128 || !clientIdPattern.test(options.clientId) ||
      options.mcpClientId !== undefined && (typeof options.mcpClientId !== "string" || options.mcpClientId.length > 128 || !clientIdPattern.test(options.mcpClientId)) ||
      options.workspaceFromRequest !== undefined && typeof options.workspaceFromRequest !== "boolean" ||
      !(options.workspaceFromRequest && (options.workspace === undefined || options.workspace === "")) &&
        (typeof options.workspace !== "string" || !workspacePattern.test(options.workspace)) ||
      (options.mcpResource !== undefined) !== (options.verifyMcpToken !== undefined) ||
      options.verifyMcpToken !== undefined && typeof options.verifyMcpToken !== "function" ||
      !options.permissions || typeof options.permissions !== "object" || Array.isArray(options.permissions) ||
      options.stdioSession !== undefined && !Effect.isEffect(options.stdioSession)) throw new Error("invalid Heimdall access options")
  const { clientId, workspace = "", workspaceFromRequest, stdioSession, verifyMcpToken } = options
  const mcpClientId = options.mcpClientId ?? clientId
  const permissions: Record<string, string> = Object.create(null)
  for (const [operation, permission] of Object.entries(options.permissions)) {
    if (operation.length > 160 || !operationId.test(operation) || typeof permission !== "string" || permission.length > 128 || permission !== Public && !permissionId.test(permission)) throw new Error("invalid Heimdall access options")
    permissions[operation] = permission
  }
  return { clientId, mcpClientId, workspace, workspaceFromRequest, stdioSession, verifyMcpToken, transport: transportOptions(options), permissions: Object.freeze(permissions) }
}

function heimdallCall<A>(call: () => Effect.Effect<A, unknown>): Effect.Effect<A, Error> {
  return Effect.suspend(call).pipe(Effect.catchCause(cause => Cause.hasInterruptsOnly(cause)
    ? Effect.interrupt
    : Effect.fail(heimdallFailure(cause.reasons.find(reason => reason._tag === "Fail")?.error))))
}

function makeHeimdallPolicy<Actor extends HeimdallActor>(backend: {
  authenticate(handle: string, clientId: string): Effect.Effect<Actor, unknown>
  require(workspace: string, actor: Actor, permission: string): Effect.Effect<void, unknown>
}, { clientId, mcpClientId, workspace: fixed, workspaceFromRequest, stdioSession, verifyMcpToken, transport, permissions }: ReturnType<typeof validateHeimdallOptions>, issuer: unknown): Policy {
  const handlePattern = /^[A-Za-z0-9_-]{1,128}$/
  const actors = new WeakMap<Principal, { actor: Actor; granted: ReadonlySet<string> | undefined }>()
  const policy: Policy = Object.freeze({
    authenticate: (credentials: Credentials) => Effect.gen(function* () {
      let handle = credentials.bearer
      if (credentials.transport === "mcp-stdio") {
        if (!stdioSession || handle !== "") return yield* Effect.fail(new Unauthenticated())
        handle = yield* heimdallCall(() => stdioSession)
      }
      let linked: { issuer: string; subject: string; workspace: string; granted: ReadonlySet<string> } | undefined
      if (credentials.transport === "mcp" && verifyMcpToken && transport.mcpResource) {
        const token = handle, resource = transport.mcpResource.resource
        if (!token || token.length > 16384) return yield* Effect.fail(new Unauthenticated())
        const grant = yield* heimdallCall(() => verifyMcpToken(token, resource))
        if (!grant || grant.sessionHandle === token || !grant.subject || !grant.issuer ||
            typeof grant.workspace !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(grant.workspace) ||
            !Array.isArray(grant.permissions) || grant.permissions.some(permission =>
              typeof permission !== "string" || permission.length > 128 || !permissionId.test(permission)))
          return yield* Effect.fail(new Unauthenticated())
        handle = grant.sessionHandle
        linked = { issuer: grant.issuer, subject: grant.subject, workspace: grant.workspace, granted: new Set(grant.permissions) }
      }
      if (typeof handle !== "string" || !handlePattern.test(handle)) return yield* Effect.fail(new Unauthenticated())
      const workspace = credentials.requestedWorkspace || fixed || (workspaceFromRequest && linked ? linked.workspace : "")
      if ((!workspaceFromRequest && workspace !== fixed) || (linked && workspace !== linked.workspace) || !/^[A-Za-z0-9_-]{1,128}$/.test(workspace)) return yield* Effect.fail(new Forbidden())
      const selectedClientId = credentials.transport === "mcp" || credentials.transport === "mcp-stdio" ? mcpClientId : clientId
      const actor = yield* heimdallCall(() => backend.authenticate(handle, selectedClientId))
      if (!actor || typeof actor !== "object") return yield* Effect.fail(new Unauthenticated())
      const issuer = actor.issuer, subject = actor.subject, actorClientId = actor.clientId
      if (typeof issuer !== "string" || !issuer || issuer.length > 2048 || issuer.trim() !== issuer || /[\u0000-\u001f\u007f]/.test(issuer) ||
          typeof subject !== "string" || !subject || subject.length > 1024 || subject.trim() !== subject || /[\u0000-\u001f\u007f]/.test(subject)) return yield* Effect.fail(new Unauthenticated())
      if (linked && (linked.issuer !== issuer || linked.subject !== subject)) return yield* Effect.fail(new Unauthenticated())
      if (actorClientId !== selectedClientId) return yield* Effect.fail(new Forbidden())
      const principal = Object.freeze({ subject, workspace })
      actors.set(principal, { actor, granted: linked?.granted })
      return principal
    }),
    authorize: (principal: Principal, operation: string) => Effect.gen(function* () {
      const evidence = actors.get(principal)
      if (!evidence) return yield* Effect.fail(new Unauthenticated())
      const { actor, granted } = evidence
      if (!Object.hasOwn(permissions, operation)) return false
      const permission = permissions[operation]!
      if (permission === Public) return true
      if (granted && !granted.has(permission)) return yield* Effect.fail(new InsufficientScope())
      yield* heimdallCall(() => backend.require(principal.workspace, actor, permission))
      return true
    }),
  })
  settings.set(policy, Object.freeze({ transport, permissions }))
  snapshots.set(policy, (original, snapshot) => {
    const evidence = actors.get(original)
    if (evidence) {
      actors.set(snapshot, evidence)
      bindings.set(snapshot, { actor: evidence.actor, client: issuer })
    }
  })
  return policy
}
