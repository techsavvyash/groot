import { createServer, IncomingMessage } from "node:http"
import { NodeHttpServer, NodeRuntime, NodeStdio } from "@effect/platform-node"
import { Cause, Context, Deferred, Effect, Exit, Layer, Logger, Option, Runtime, Schema, SchemaGetter, Stdio } from "effect"
import * as Fault from "./fault.ts"
import { integerInput, mcpIntegerGuard } from "./json-integers.ts"
import { guardMcpFrames } from "./mcp-frames.ts"
import { maxHttpSessions, sessionOwner, SessionOwners } from "./mcp-sessions.ts"
import { documentAccess, operationAccess, publicErrors, toolContractMeta } from "./contract-public.ts"
import * as Access from "./access.ts"
import * as Config from "./config.ts"
import { stdioEnabled } from "./project.ts"
import { observe, classifyCause, type Transport } from "./telemetry.ts"
import type { Scope } from "effect"
import type { CustomTransport } from "./transports.ts"
import { McpProtocol, McpSchema, McpServer, Tool, Toolkit } from "effect/ai"
import { FindMyWay, Headers, HttpEffect, HttpIncomingMessage, HttpRouter, HttpServerRequest, HttpServerResponse } from "effect/http"
import * as ByteSize from "effect/ByteSize"
import { HttpApi, HttpApiBuilder, HttpApiEndpoint, HttpApiError, HttpApiGroup, HttpApiMiddleware, HttpApiSchema, OpenApi } from "effect/http-api"

export interface Contract { readonly input: Schema.Top & Schema.Codec<unknown, unknown, never, never>; readonly output: Schema.Top & Schema.Codec<unknown, unknown, never, never>; readonly operationId?: string; readonly readOnly?: boolean; readonly strictInput?: boolean; readonly validationStatus?: 422; readonly method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE"; readonly path?: `/${string}`; readonly toolName?: string; readonly summary?: string }
export interface Operation<I = unknown, O = unknown> {
  readonly feature: string
  readonly name: string
  execute(value: I): Effect.Effect<O, unknown>
  readonly contract?: Contract
  readonly http: boolean
  readonly mcp: boolean
  readonly faults?: readonly Fault.Definition[]
  readonly declaredErrors?: readonly string[]
  readonly dependencies?: readonly string[]
}

const Input = Schema.Struct({ value: Schema.String })
const Output = Schema.Struct({ result: Schema.String })
class PublicInvalid extends Schema.TaggedError<PublicInvalid>()("PublicInvalid", { code: Schema.String, message: Schema.String }, { httpApiStatus: 400 }) {}
class PublicUnavailable extends Schema.TaggedError<PublicUnavailable>()("PublicUnavailable", { code: Schema.String, message: Schema.String }, { httpApiStatus: 503 }) {}
class PublicInternal extends Schema.TaggedError<PublicInternal>()("PublicInternal", { code: Schema.String, message: Schema.String }, { httpApiStatus: 500 }) {}
const PublicBody = Schema.Struct({ code: Schema.String, message: Schema.String })
const InvalidResponse = PublicBody.pipe(Schema.decodeTo(PublicInvalid, { decode: SchemaGetter.transform(value => ({ ...value, _tag: "PublicInvalid" as const })), encode: SchemaGetter.transform(({ code, message }) => ({ code, message })) }), HttpApiSchema.status(400))
const UnavailableResponse = PublicBody.pipe(Schema.decodeTo(PublicUnavailable, { decode: SchemaGetter.transform(value => ({ ...value, _tag: "PublicUnavailable" as const })), encode: SchemaGetter.transform(({ code, message }) => ({ code, message })) }), HttpApiSchema.status(503))
const InternalResponse = PublicBody.pipe(Schema.decodeTo(PublicInternal, { decode: SchemaGetter.transform(value => ({ ...value, _tag: "PublicInternal" as const })), encode: SchemaGetter.transform(({ code, message }) => ({ code, message })) }), HttpApiSchema.status(500))
const PublicFailure = Schema.Union([Schema.Literal("Internal error"), Schema.Struct({ code: Schema.String, message: Schema.String })])
class McpAccess extends Context.Service<McpAccess, Effect.Effect<Access.Decision>>()("groot/McpAccess") {}
class RequestMarker extends Context.Service<RequestMarker, { ran: boolean; fault?: Fault.PublicFault }>()("groot/RequestMarker") {}
class RequestObservation extends HttpApiMiddleware.Service<RequestObservation, { provides: RequestMarker }>()("groot/RequestObservation") {}

function operationName({ feature, name }: Operation): string {
  return `${feature}_${name}`.replaceAll("-", "_")
}

// The HTTP SDK keys groups by their normalized names, independently of the
// public OpenAPI operation ID. A collision must never select another guard.
function validateRegistrations(operations: readonly Operation[], http = true, mcp = true) {
  const groups = new Set<string>(), identifiers = new Set<string>(), routes = new Set<string>(), tools = new Set<string>()
  const register = (set: Set<string>, key: string) => {
    if (set.has(key)) throw new Error("duplicate operation registration")
    set.add(key)
  }
  for (const operation of operations) {
    const id = operationName(operation)
    if (http && operation.http) {
      register(groups, id)
      register(identifiers, operation.contract?.operationId ?? id)
      register(routes, (operation.contract?.method ?? "POST") + " " + (operation.contract?.path ?? `/v1/${operation.feature}/${operation.name}`))
    }
    if (mcp && operation.mcp) register(tools, operation.contract?.toolName ?? id)
  }
}

function execute<E>(operation: Operation, value: unknown, transport: Transport, failure: (fault: Fault.PublicFault) => E) {
  return Effect.flatMap(Effect.serviceOption(RequestMarker), marker => {
    if (Option.isSome(marker)) marker.value.ran = true
    let classified: Fault.PublicFault | undefined
    const safe = Config.pinOperation(Effect.suspend(() => operation.execute(value))).pipe(
      Effect.map(result => operation.contract ? result : ({ result })),
      Effect.catchCause(cause => {
        if (Cause.hasInterruptsOnly(cause)) return Effect.interrupt
        classified = classifyCause(cause, operation.faults ?? [], operation.declaredErrors ?? [])
        if (transport === "mcp" && classified.code === "groot.internal") classified = { ...classified, code: "groot.tool_failed" }
        if (Option.isSome(marker)) marker.value.fault = classified
        return Effect.fail(failure(classified))
      })
    )
    return Option.isSome(marker)
      ? safe
      : observe(`operation:${operation.feature}/${operation.name}`, transport, safe, () => classified ?? Fault.classify(undefined, [], []))
  })
}

function validationResponses(method: string) {
  const statuses = method === "GET" || method === "DELETE" ? [422] : [400, 413, 415, 422]
  const schema = {
    type: "object", additionalProperties: false, required: ["code", "message"],
    properties: { code: { type: "string" }, message: { type: "string" } }
  }
  return Object.fromEntries(statuses.map(status => [String(status), {
    description: status === 413 ? "Request body too large" : "Invalid request",
    content: { "application/json": { schema } }
  }]))
}

function httpGroup(operation: Operation, protectedAccess: boolean) {
  const id = operationName(operation)
  const method = operation.contract?.method ?? "POST"
  const path = operation.contract?.path ?? `/v1/${operation.feature}/${operation.name}`
  const declared = publicErrors(operation.faults ?? [], operation.declaredErrors ?? [])
  const invalid = InvalidResponse
  const unavailable = UnavailableResponse
  const error = [
    ...(declared.some(entry => entry.status === 400) ? [invalid] : []),
    ...(declared.some(entry => entry.status === 503) ? [unavailable] : []),
    InternalResponse,
  ]
  let endpoint = HttpApiEndpoint.make(method)("execute", path, {
    ...(["GET", "DELETE"].includes(method) ? { query: operation.contract?.input ?? Input } : { payload: operation.contract?.input ?? Input }),
    success: operation.contract?.output ?? Output,
    error,
  }).annotate(OpenApi.Identifier, operation.contract?.operationId ?? id).middleware(RequestObservation)
  if (operation.contract?.strictInput) endpoint = endpoint.annotate(HttpApi.PayloadParseOptions, { onExcessProperty: "error" }).annotate(HttpApi.QueryParseOptions, { onExcessProperty: "error" })
  if (operation.contract?.summary) endpoint = endpoint.annotate(OpenApi.Summary, operation.contract.summary)
  if (protectedAccess || declared.length || operation.contract?.validationStatus === 422) endpoint = endpoint.annotate(OpenApi.Transform, spec => {
    const visible = protectedAccess ? operationAccess(spec) : spec
    return {
      ...visible,
      ...(declared.length ? { "x-groot-errors": declared } : {}),
      ...(operation.contract?.validationStatus === 422 ? {
        responses: { ...validationResponses(method), ...(visible.responses as Record<string, unknown>) }
      } : {}),
    }
  })
  return HttpApiGroup.make(id).add(endpoint)
}

function businessAPI(protectedAccess: boolean, name = "Groot") {
  const api = HttpApi.make("Groot").annotate(OpenApi.Title, name).annotate(OpenApi.Version, "1.0.0")
  return protectedAccess ? api.annotate(OpenApi.Transform, documentAccess) : api
}

function httpRoutes(operations: readonly Operation[], policy?: Access.Policy, name?: string) {
  const exposed = operations.filter((operation) => operation.http)
  const api = businessAPI(Boolean(policy), name)
  // A session for one operation does not grant access to the full API
  // inventory. Protected hosts publish their specification through the CLI.
  const options = policy || process.env.GROOT_ENV === "production" ? {} : { openapiPath: "/openapi.json" as const }
  const [first, ...rest] = exposed
  if (!first) return HttpApiBuilder.layer(api, options)

  const exposedApi = api.add(httpGroup(first, Boolean(policy)), ...rest.map(operation => httpGroup(operation, Boolean(policy))))
  const integerChecks = new Map(exposed.flatMap(entry => entry.contract?.validationStatus === 422
    ? [[entry, integerInput(entry.contract.input)] as const] : []))
  const byGroup = new Map(exposed.map(operation => [operationName(operation), operation]))
  const observation = Layer.succeed(RequestObservation, (effect, { group }) => {
    const operation = byGroup.get(group.identifier)
    if (!operation) throw new Error("unregistered HTTP group")
    return Effect.suspend(() => {
      const marker: RequestMarker["Service"] = { ran: false }
      const reject = (status: 400 | 413 | 415 | 422) => {
        const fault = { code: "groot.invalid_request", message: status === 413 ? "Request body too large" : "Invalid request", status, outcome: "rejected" as const }
        marker.fault = fault
        return Effect.succeed(HttpServerResponse.jsonUnsafe({ code: fault.code, message: fault.message }, { status }))
      }
      const guarded = Effect.gen(function* () {
        if (policy) {
          const principal = yield* Effect.serviceOption(Access.Current)
          if (Option.isNone(principal)) {
            marker.fault = { code: "groot.unauthenticated", message: "Authentication required", status: 401, outcome: "rejected" }
            return accessFailure({ allowed: false, status: 401, code: marker.fault.code, message: marker.fault.message })
          }
          const decision = yield* Access.authorize(policy, principal.value, [`operation:${operation.feature}/${operation.name}`, ...(operation.dependencies ?? [])])
          if (!decision.allowed) {
            const fault = { code: decision.code, message: decision.message, status: decision.status, outcome: decision.status === 503 ? "failed" as const : "rejected" as const }
            marker.fault = fault
            return accessFailure(decision)
          }
        }
        if (operation?.contract?.validationStatus === 422 && !["GET", "DELETE"].includes(operation.contract.method ?? "POST")) {
          const requestOption = yield* Effect.serviceOption(HttpServerRequest.HttpServerRequest)
          if (Option.isNone(requestOption)) return yield* effect
          const request = requestOption.value
          const media = request.headers["content-type"]?.split(";", 1)[0]?.trim().toLowerCase()
          if (media && media !== "application/json" && !/^application\/[a-z0-9!#$%&'*+.^_`|~-]+\+json$/.test(media)) return yield* reject(415)
          const read = yield* Effect.match(request.text, {
            onFailure: error => ({ ok: false as const, tooLarge: error.reason._tag === "RequestParseError" && error.reason.reason === "BodyTooLarge" }),
            onSuccess: body => ({ ok: true as const, body }),
          })
          if (!read.ok) return yield* reject(read.tooLarge ? 413 : 400)
          const body = read.body
          if (body.length === 0) return yield* reject(400)
          if (integerChecks.get(operation)?.(body) === false) return yield* reject(422)
          // Reuse the bounded body when Effect applies the native schema.
          const normalized = request.modify({ headers: Headers.set(request.headers, "content-type", "application/json") })
          const captured = new Proxy(normalized, { get(target, property) {
            return property === "text" ? Effect.succeed(body) : Reflect.get(target, property, target)
          } })
          return yield* Effect.provideService(effect, HttpServerRequest.HttpServerRequest, captured)
        }
        return yield* effect
      })
      const validated = operation?.contract?.validationStatus === 422 ? Effect.catch(guarded, error => {
        if (!HttpApiError.HttpApiSchemaError.is(error)) return Effect.fail(error)
        if (error.kind === "Body" || error.kind === "ResponseHeaders") {
          marker.fault = { code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" }
          return Effect.succeed(HttpServerResponse.jsonUnsafe({ code: "groot.internal", message: "Internal error" }, { status: 500 }))
        }
        const issue = error.cause.issue
        const malformed = error.kind === "Payload" && issue._tag === "InvalidValue" && issue.annotations?.message === "Expected a valid JSON body"
        return reject(malformed ? 400 : 422)
      }) : guarded
      const provided = Effect.provideService(validated, RequestMarker, marker)
      return observe(`operation:${operation.feature}/${operation.name}`, "http", provided,
        () => marker.fault ?? (marker.ran
          ? { code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" as const }
          : { code: "groot.invalid_request", message: "Invalid request", status: 400, outcome: "rejected" as const }),
        () => marker.fault)
    })
  })
  const handle = (operation: Operation) =>
    HttpApiBuilder.group(exposedApi, operationName(operation), (handlers) =>
      handlers.handle("execute", (request) => {
        const decoded = request as { readonly query?: unknown; readonly payload?: unknown }
        const input = decoded.query ?? decoded.payload
        return execute(operation, operation.contract ? input : (input as { value: string }).value, "http", fault => fault.status === 400 ? new PublicInvalid({ code: fault.code, message: fault.message }) : fault.status === 503 ? new PublicUnavailable({ code: fault.code, message: fault.message }) : new PublicInternal({ code: fault.code, message: fault.message })) }))
  return HttpApiBuilder.layer(exposedApi, options).pipe(
    Layer.provide([handle(first).pipe(Layer.provide(observation)), ...rest.map(entry => handle(entry).pipe(Layer.provide(observation)))])
  )
}

/** Effect encodes an empty struct as a non-object schema. MCP requires an object root. */
function mcpParameters(input: Contract["input"] | undefined) {
  if (!input) return Input
  const ast = input.ast
  if (ast._tag === "Objects" && ast.propertySignatures.length === 0 && ast.indexSignatures.length === 0 && !ast.encoding && (!ast.checks || ast.checks.length === 0)) return Tool.EmptyParams
  return input
}

function mcpTool(operation: Operation, policy?: Access.Policy, transport: "mcp" | "mcp-stdio" = "mcp", stdioAuth?: WeakMap<object, Effect.Effect<Access.Decision>>) {
  const name = operation.contract?.toolName ?? operationName(operation)
  const tool = Tool.make(name, {
    description: operation.contract?.summary ?? `Run ${operation.feature} ${operation.name}`,
    parameters: mcpParameters(operation.contract?.input),
    success: operation.contract?.output ?? Output,
    failure: PublicFailure
  })
  const meta = toolContractMeta(publicErrors(operation.faults ?? [], operation.declaredErrors ?? []), Boolean(policy), `operation:${operation.feature}/${operation.name}`)
  const readable = operation.contract?.readOnly === undefined ? tool : tool.annotate(Tool.Readonly, operation.contract.readOnly)
  const annotated = operation.contract?.strictInput ? readable.annotate(Tool.Strict, true) : readable
  const toolkit = Toolkit.make(meta ? annotated.annotate(Tool.Meta, meta) : annotated)
  const required = [`operation:${operation.feature}/${operation.name}`, ...(operation.dependencies ?? [])]
  const decide = (headers: Readonly<Record<string, string | undefined>>, requestContext: object) => {
    if (!policy) return Effect.succeed({ allowed: true, principal: { subject: "local", workspace: "" } } as Access.Decision)
    return Effect.flatMap(Effect.serviceOption(Access.Current), current => {
      if (Option.isSome(current)) return Access.authorize(policy, current.value, required)
      const credentials = credentialsFromHeaders(transport === "mcp-stdio" ? {} : headers, transport, "", false)
      if (transport !== "mcp-stdio" || !stdioAuth) return Access.check(policy, credentials, required)
      // Each SDK request has one context object shared by its visibility gates.
      // Keep only weakly keyed request-local authentication, never decisions.
      const authentication = Effect.suspend(() => {
        const existing = stdioAuth.get(requestContext)
        if (existing) return Effect.succeed(existing)
        return Effect.map(Effect.cached(Access.check(policy, credentials, [])), cached => {
          const already = stdioAuth.get(requestContext)
          if (already) return already
          stdioAuth.set(requestContext, cached)
          return cached
        })
      })
      return Effect.flatMap(authentication, cached => Effect.flatMap(cached, decision =>
        decision.allowed ? Access.authorize(policy, decision.principal, required) : Effect.succeed(decision)))
    })
  }
  // Middleware results are opaque. Adapt the typed registration instead so
  // the SDK still owns discovery, decoding, output encoding and the protocol.
  // Only evaluate this check when a tool is called. Discovery already has
  // its own visibility check and must not authorize each listed tool twice.
  const authorization = McpServer.middleware<{ provides: McpAccess }>()((effect, { headers, requestContext }) =>
    Effect.provideService(effect, McpAccess, decide(headers, requestContext)))
  const registration = Layer.updateService(McpServer.McpServer, server => ({
    ...server,
    addTool: entry => server.addTool({
      ...entry,
      handle: payload => Effect.suspend(() => {
        const marker: RequestMarker["Service"] = { ran: false }
        const failed: Fault.PublicFault = { code: "groot.tool_failed", message: "Internal error", status: 500, outcome: "failed" }
        const reject = (fault: Fault.PublicFault) => {
          marker.fault = fault
          return Effect.succeed(new McpSchema.CallToolResult({
            isError: true, _meta: { "groot.dev/code": fault.code },
            content: [{ type: "text", text: fault.message }]
          }))
        }
        const invoke = Effect.gen(function* () {
          // Check access before decoding arguments, including malformed ones.
          const check = yield* Effect.serviceOption(McpAccess)
          if (Option.isNone(check)) {
            return yield* reject({ status: 401, code: "groot.unauthenticated", message: "Authentication required", outcome: "rejected" })
          }
          const access = yield* check.value
          if (!access.allowed) return yield* reject({ ...access, outcome: access.status === 503 ? "failed" : "rejected" })
          const result = yield* entry.handle(payload).pipe(
            Effect.provideService(Access.Current, access.principal),
            Effect.provideService(RequestMarker, marker),
            Effect.catchTag("InvalidParams", error => {
              if (marker.ran) return Effect.fail(error)
              return reject({ code: "groot.invalid_request", message: "Invalid request", status: 400, outcome: "rejected" })
            })
          )
          if (!(result instanceof McpSchema.CallToolResult) || !result.isError) return result
          // An encoder failure can turn a successful handler into a failed call.
          if (!marker.fault) return yield* reject(failed)
          return new McpSchema.CallToolResult({ ...result, _meta: { ...result._meta, "groot.dev/code": marker.fault.code } })
        })
        return observe(`operation:${operation.feature}/${operation.name}`, "mcp", invoke, () => failed, () => marker.fault)
      })
    })
  }))
  const visibility = McpServer.visibility(({ headers, method, requestContext }) => {
    if (method === "tools/call") return Effect.succeed(true)
    return Effect.flatMap(decide(headers, requestContext), (decision): Effect.Effect<boolean, McpSchema.InvalidRequest | McpSchema.InternalError> => {
      if (decision.allowed || decision.status === 403) return Effect.succeed(decision.allowed)
      return Effect.fail(decision.status === 503
        ? new McpSchema.InternalError({ message: decision.message })
        : new McpSchema.InvalidRequest({ message: decision.message }))
    })
  })
  return McpServer.toolkit(toolkit).pipe(
    registration,
    Layer.provide(visibility.layer),
    Layer.provide(authorization.layer),
    Layer.provide(toolkit.toLayer({
      [name]: payload => execute(operation, operation.contract ? payload : (payload as { value: string }).value,
        "mcp", fault => fault.status === 500 ? "Internal error" as const : { code: fault.code, message: fault.message })
    }))
  )
}

function accessFailure(decision: Extract<Access.Decision, { allowed: false }>) {
  return HttpServerResponse.jsonUnsafe({ code: decision.code, message: decision.message }, {
    status: decision.status, headers: decision.status === 401 ? { "www-authenticate": "Bearer" } : {},
  })
}
function credentialsFromHeaders(headers: Readonly<Record<string, string | undefined>>, transport: "http" | "mcp" | "mcp-stdio", peer: string, proxied: boolean): Access.Credentials {
  const match = /^Bearer\s+(\S+)$/i.exec(headers.authorization ?? "")
  return { bearer: match?.[1] ?? "", requestedWorkspace: headers["x-groot-workspace"] ?? "", transport, peer, proxied }
}
function localHost(host: string): boolean {
  let clean = host.toLowerCase()
  if (clean.startsWith("[")) clean = /^\[([^\]]+)\](?::\d+)?$/.exec(clean)?.[1] ?? ""
  else if ((clean.match(/:/g) ?? []).length === 1) clean = clean.replace(/:\d+$/, "")
  if (clean.startsWith("::ffff:")) clean = clean.slice(7)
  return clean === "localhost" || clean === "::1" || /^127(?:\.\d{1,3}){3}$/.test(clean)
}

type RuntimeState = { inflight: number; draining: boolean; bodyBytes: number; concurrent: number; requestTimeoutMs: number; drainTimeoutMs: number; shutdown: Deferred.Deferred<void> }
const mcpRoute = FindMyWay.make<boolean>()
mcpRoute.on(["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"], "/mcp", true)
function admission(policy: Access.Policy | undefined, state: RuntimeState, guard?: (text: string) => string) {
  const owners = new SessionOwners()
  return HttpRouter.middleware<{ provides: Access.Current }>()(effect => Effect.gen(function* () {
    const request = yield* HttpServerRequest.HttpServerRequest
    // These reserved routes never consume Access.Current; no synthetic principal is installed.
    if (request.method === "GET" && (request.url === "/healthz" || request.url === "/readyz")) return yield* (effect as Effect.Effect<HttpServerResponse.HttpServerResponse, unknown, never>)
    if (state.draining) return HttpServerResponse.jsonUnsafe({ code: "groot.shutting_down", message: "Service is draining" }, { status: 503 })
    if (state.inflight >= state.concurrent) return HttpServerResponse.jsonUnsafe({ code: "groot.busy", message: "Too many requests" }, { status: 429 })
    state.inflight++
    const admitted = Effect.gen(function* () {
    const headers = request.headers, peer = Option.getOrUndefined(request.peerAddress) ?? ""
    const proxied = Object.keys(headers).some(key => key === "forwarded" || key === "via" || key === "x-real-ip" || key.startsWith("x-forwarded-"))
    const length = Number(headers["content-length"] ?? 0)
    if (Number.isFinite(length) && length > state.bodyBytes) return HttpServerResponse.jsonUnsafe({ code: "groot.invalid_request", message: "Request body too large" }, { status: 413 })
    if (!policy) {
      const origin = headers.origin
      let validOrigin = headers["sec-fetch-site"] !== "cross-site"
      if (origin) { try { const parsed = new URL(origin); validOrigin &&= ["http:", "https:"].includes(parsed.protocol) && parsed.host.toLowerCase() === (headers.host ?? "").toLowerCase() } catch { validOrigin = false } }
      if (!localHost(peer) || !localHost(headers.host ?? "") || proxied || !validOrigin) return HttpServerResponse.jsonUnsafe({ code: "groot.unauthenticated", message: "Authentication required" }, { status: 401 })
    }
    // Use the same URL normalization as Effect's router for both checks.
    const isMcp = mcpRoute.find(request.method, request.url) !== undefined
    let principal: Access.Principal = { subject: "local", workspace: "" }
    let owner: string | undefined
    const session = headers["mcp-session-id"]
    if (policy) {
      const fields = request.source instanceof IncomingMessage ? request.source.headersDistinct : undefined
      const workspace = headers["x-groot-workspace"]
      if ((fields?.["x-groot-workspace"]?.length ?? 0) > 1 || workspace === "" || workspace?.includes(","))
        return accessFailure({ allowed: false, status: 403, code: "groot.forbidden", message: "Access denied" })
      if ((fields?.authorization?.length ?? 0) > 1)
        return accessFailure({ allowed: false, status: 401, code: "groot.unauthenticated", message: "Authentication required" })
      const credentials = credentialsFromHeaders(headers, isMcp ? "mcp" : "http", peer, proxied)
      const decision = yield* Access.check(policy, credentials, [])
      if (!decision.allowed) return accessFailure(decision)
      principal = decision.principal
      if (isMcp) {
        owner = sessionOwner(principal, Access.bindsSessionCredential(policy) ? credentials.bearer : undefined)
        if (session !== undefined && !owners.accepts(session, owner)) {
          return HttpServerResponse.jsonUnsafe({
            jsonrpc: "2.0", id: null, error: { code: -32600, message: "Unknown or expired MCP session" },
          }, { status: 404 })
        }
      }
    }
    const handler = guard && request.method === "POST" && isMcp
      ? Effect.provideService(effect, HttpServerRequest.HttpServerRequest, new Proxy(request, {
        get(target, property) {
          return property === "text" ? Effect.map(target.text, guard) : Reflect.get(target, property, target)
        }
      }))
      : effect
    const response = yield* handler.pipe(
      Effect.provideService(HttpIncomingMessage.MaxBodySize, ByteSize.bytes(state.bodyBytes)),
      Effect.provideService(Access.Current, principal)
    )
    if (owner !== undefined) {
      const verified = owner
      // The SDK adds the initialization header in its pre-response callback.
      // Append ours after dispatch so we bind only a server-issued ID.
      yield* HttpEffect.appendPreResponseHandler((_, final) => Effect.sync(() => {
        const issued = final.headers["mcp-session-id"]
        if (issued && final.status >= 200 && final.status < 300) owners.remember(issued, verified)
        if (session && (final.status === 404 || request.method === "DELETE" && final.status >= 200 && final.status < 300))
          owners.forget(session)
        return final
      }))
    }
    return response
    })
    const draining = Effect.as(Deferred.await(state.shutdown), HttpServerResponse.jsonUnsafe({ code: "groot.shutting_down", message: "Service is draining" }, { status: 503 }))
    const timed = Effect.timeoutOrElse(Effect.raceFirst(Effect.interruptible(admitted), draining), { duration: state.requestTimeoutMs, orElse: () => Effect.succeed(HttpServerResponse.jsonUnsafe({ code: "groot.timeout", message: "Request timed out" }, { status: 504 })) })
    return yield* Effect.ensuring(timed, Effect.sync(() => { state.inflight-- }))
  }), { global: true })
}

function listenAddress(raw: string): { host?: string; port: number } {
  const match = /^(?:\[([^\]]+)\]|([^:]*)):(\d+)$/.exec(raw)
  const port = Number(match?.[3])
  if (!match || port > 65535) throw new Error("GROOT_ADDR must be a host:port address")
  const host = match[1] || match[2]
  return host ? { host, port } : { port }
}

/** Launch a single HTTP listener with native Effect HTTP API and MCP hosts. */
export interface Startup { readonly operations: readonly Operation[]; readonly http: boolean; readonly mcp: boolean }
export function run(operations: readonly Operation[] | Effect.Effect<readonly Operation[] | Startup, unknown, Scope.Scope>, options: { readonly name?: string; readonly telemetry?: Layer.Layer<any, never, never>; readonly access?: Access.Policy | undefined; readonly limits?: Access.Limits | undefined; readonly readiness?: readonly Access.ReadyCheck[] | undefined; readonly custom?: readonly CustomTransport[] | undefined } = {}): void {
  const program = Effect.scoped(Effect.gen(function* () {
    const stdio = stdioEnabled()
    const address = listenAddress(stdio ? "127.0.0.1:0" : process.env.GROOT_ADDR || "127.0.0.1:8080")
    const limit = (value: number | undefined, fallback: number) => { const result = value ?? fallback; if (!Number.isSafeInteger(result) || result <= 0) throw new Error("invalid runtime limit"); return result }
    const shutdown = Deferred.makeUnsafe<void>()
    const state: RuntimeState = { shutdown, inflight: 0, draining: false, bodyBytes: limit(options.limits?.bodyBytes, 1048576), concurrent: limit(options.limits?.concurrent, 128), requestTimeoutMs: limit(options.limits?.requestTimeoutMs, 30000), drainTimeoutMs: limit(options.limits?.drainTimeoutMs, 10000) }
    const readyTimeoutMs = limit(options.limits?.readyTimeoutMs, 1000)
    if (!stdio && !options.access && (!address.host || !localHost(address.host))) return yield* Effect.fail(new Error("non-loopback listener requires an access policy"))
    const reserved = (route: string) => ["/healthz", "/readyz", "/openapi.json", "/docs", "/mcp"].some(path => route === path || route.startsWith(path + "/"))
    if (options.custom?.some(entry => entry.routes?.some(route => reserved(route.path)))) return yield* Effect.fail(new Error("reserved management path"))
    if (options.access && options.custom?.some(entry => entry.layer)) return yield* Effect.fail(new Error("custom transports require an integrated access policy"))
    if (options.access && (typeof options.access.authenticate !== "function" || typeof options.access.authorize !== "function")) return yield* Effect.fail(new Error("invalid access policy"))
    const started = Effect.isEffect(operations) ? yield* operations : operations
    const profile: Startup = Array.isArray(started) ? { operations: started, http: true, mcp: true } : started as Startup
    const entries = profile.operations.filter(operation => (profile.http && operation.http) || (profile.mcp && operation.mcp))
    validateRegistrations(entries, profile.http, profile.mcp)
    for (const operation of entries) {
      if (!/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(operation.feature) || operation.feature.length > 64 || !/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(operation.name) || operation.name.length > 64) throw new Error("invalid operation identifier")
      if (operation.http && operation.contract?.path && reserved(operation.contract.path)) throw new Error("reserved management path")
      Fault.declare(operation.faults ?? [], operation.declaredErrors ?? [])
    }
    const enabledTools = entries.filter(operation => profile.mcp && operation.mcp)
    const guard = mcpIntegerGuard(new Map(enabledTools.map(operation =>
      [operation.contract?.toolName ?? operationName(operation), operation.contract?.input ?? Input])))
    if (stdio) {
      if (!profile.mcp) return yield* Effect.fail(new Error("MCP transport is disabled"))
      const stdioAuth = new WeakMap<object, Effect.Effect<Access.Decision>>()
      const registrations = Layer.mergeAll(Layer.empty, ...enabledTools.map(operation => mcpTool(operation, options.access, "mcp-stdio", stdioAuth)))
      const server = McpServer.layerStdio({
        name: "Groot", version: "1.0.0",
        protocols: [McpProtocol.v2025_11_25, McpProtocol.v2025_06_18, McpProtocol.v2025_03_26],
        registrations, onStdinEnd: "drain", maxBufferSize: state.bodyBytes
      })
      const incoming = guard ? Layer.updateService(server, Stdio.Stdio, io => ({
        ...io, stdin: guardMcpFrames(io.stdin, state.bodyBytes, guard)
      })) : server
      return yield* Layer.launch(incoming.pipe(Layer.provide(NodeStdio.layer)))
    }
    const health = HttpRouter.add("GET", "/healthz", HttpServerResponse.jsonUnsafe({ status: "ok" }))
    const notReady = HttpServerResponse.jsonUnsafe({ code: "groot.not_ready", message: "Not ready" }, { status: 503 })
    const ready = HttpRouter.add("GET", "/readyz", Effect.suspend(() => {
      if (state.draining) return Effect.succeed(notReady)
      const checks = Effect.as(Effect.all(options.readiness ?? []), HttpServerResponse.jsonUnsafe({ status: "ready" })).pipe(Effect.catch(() => Effect.succeed(notReady)))
      return Effect.timeoutOrElse(checks, { duration: readyTimeoutMs, orElse: () => Effect.succeed(notReady) })
    }))
    const tools = enabledTools.map(operation => mcpTool(operation, options.access))
    const mcp = McpServer.layerHttp({
      name: "Groot",
      version: "1.0.0",
      maxSessions: maxHttpSessions,
      path: "/mcp",
      protocols: [McpProtocol.v2025_11_25, McpProtocol.v2025_06_18, McpProtocol.v2025_03_26],
      registrations: Layer.mergeAll(Layer.empty, ...tools)
    })
    const customLayers = (options.custom ?? []).flatMap(entry => {
      if (entry.layer) return [entry.layer]
      return (entry.routes ?? []).map(route => HttpRouter.add(route.method, route.path, Effect.gen(function* () {
        if (options.access) {
          const current = yield* Effect.serviceOption(Access.Current)
          if (Option.isNone(current)) return accessFailure({ allowed: false, status: 401, code: "groot.unauthenticated", message: "Authentication required" })
          const decision = yield* Access.authorize(options.access, current.value, [route.operation, ...(route.dependencies ?? [])])
          if (!decision.allowed) return accessFailure(decision)
        }
        return yield* Effect.catchCause(route.handler, () => Effect.succeed(HttpServerResponse.jsonUnsafe({ code: "groot.internal", message: "Internal error" }, { status: 500 })))
      })))
    })
    const nativeServer = createServer()
    let drainTimer: ReturnType<typeof setTimeout> | undefined
    const beginDrain = () => {
      state.draining = true
      drainTimer ??= setTimeout(() => { Deferred.doneUnsafe(state.shutdown, Effect.void); nativeServer.closeAllConnections() }, state.drainTimeoutMs)
      drainTimer.unref()
    }
    process.once("SIGTERM", beginDrain)
    process.once("SIGINT", beginDrain)
    yield* Effect.addFinalizer(() => Effect.sync(() => { process.off("SIGTERM", beginDrain); process.off("SIGINT", beginDrain); if (drainTimer) clearTimeout(drainTimer) }))
    const server = HttpRouter.serve(
      Layer.mergeAll(health, ready, admission(options.access, state, guard), profile.http ? httpRoutes(entries, options.access, options.name) : Layer.empty, profile.mcp ? mcp : Layer.empty, ...customLayers),
      { disableLogger: true }
    ).pipe(Layer.provide(NodeHttpServer.layer(() => nativeServer, { ...address, disablePreemptiveShutdown: true })))
    yield* Layer.build(server)
    yield* Effect.addFinalizer(() => Effect.gen(function* () {
      state.draining = true
      const deadline = Date.now() + state.drainTimeoutMs
      while (state.inflight > 0 && Date.now() < deadline) yield* Effect.sleep(10)
      if (state.inflight > 0) nativeServer.closeAllConnections()
    }))
    return yield* Effect.never
  }))
  const configured = options.telemetry ? Effect.provide(program, options.telemetry) : program
  let stdioLogging = false
  try { stdioLogging = stdioEnabled() } catch { /* Report invalid settings through the runtime. */ }
  if (stdioLogging) console.log = (...values: unknown[]) => console.error(...values)
  NodeRuntime.runMain(stdioLogging ? Effect.provideService(configured, Logger.LogToStderr, true) : configured, {
    teardown: (exit, onExit) => {
      if (Exit.isFailure(exit) && Cause.hasInterruptsOnly(exit.cause)) onExit(0)
      else Runtime.defaultTeardown(exit, onExit)
    }
  })
}

/** Export contracts from the same native Effect schemas used by the live host. */
export function exportContracts(operations: readonly Operation[], protectedAccess = false, name = "Groot") {
  validateRegistrations(operations)
  const schema = (value: Schema.Constraint, strict = false) => {
    const document = Schema.toJsonSchemaDocument(value, { onExcessProperty: strict ? "error" : "ignore" })
    return Object.keys(document.definitions).length ? { ...document.schema, $defs: document.definitions } : document.schema
  }
  return {
    openapi: (() => {
      const api = businessAPI(protectedAccess, name)
      const [first, ...rest] = operations.filter(operation => operation.http)
      return first ? OpenApi.fromApi(api.add(httpGroup(first, protectedAccess), ...rest.map(operation => httpGroup(operation, protectedAccess)))) : OpenApi.fromApi(api)
    })(),
    tools: { tools: operations.filter(operation => operation.mcp).map(operation => {
      const meta = toolContractMeta(publicErrors(operation.faults ?? [], operation.declaredErrors ?? []), protectedAccess, `operation:${operation.feature}/${operation.name}`)
      return {
      ...(meta ? { _meta: meta } : {}),
      name: operation.contract?.toolName ?? operationName(operation), description: operation.contract?.summary ?? `Run ${operation.feature} ${operation.name}`,
      inputSchema: schema(mcpParameters(operation.contract?.input), operation.contract?.strictInput), outputSchema: schema(operation.contract?.output ?? Output),
      annotations: { readOnlyHint: operation.contract?.readOnly ?? false, destructiveHint: !(operation.contract?.readOnly ?? false), idempotentHint: false, openWorldHint: true }
    }}) }
  }
}

/** Construct a schema-checked native operation while preserving its input and output types. */
export function operation<I extends Contract["input"], O extends Contract["output"]>(declaration: Omit<Operation<Schema.Schema.Type<I>, Schema.Schema.Type<O>>, "contract"> & { readonly contract: Omit<Contract, "input" | "output"> & { readonly input: I; readonly output: O } }): Operation<Schema.Schema.Type<I>, Schema.Schema.Type<O>> {
  return Object.freeze({ ...declaration, contract: Object.freeze({ ...declaration.contract }) })
}
