import { createServer } from "node:http"
import { NodeHttpServer, NodeRuntime, NodeStdio } from "@effect/platform-node"
import { Cause, Context, Deferred, Effect, Exit, Layer, Logger, Option, Runtime, Schema, SchemaGetter } from "effect"
import * as Fault from "./fault.ts"
import { documentAccess, operationAccess, publicErrors, toolContractMeta } from "./contract-public.ts"
import * as Access from "./access.ts"
import * as Config from "./config.ts"
import { stdioEnabled } from "./project.ts"
import { observe, classifyCause, type Transport } from "./telemetry.ts"
import type { Scope } from "effect"
import type { CustomTransport } from "./transports.ts"
import { McpProtocol, McpSchema, McpServer, Tool, Toolkit } from "effect/ai"
import { HttpIncomingMessage, HttpRouter, HttpServerRequest, HttpServerResponse } from "effect/http"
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
class McpDecision extends Context.Service<McpDecision, Access.Decision>()("groot/McpDecision") {}
class RequestMarker extends Context.Service<RequestMarker, { ran: boolean }>()("groot/RequestMarker") {}
class RequestObservation extends HttpApiMiddleware.Service<RequestObservation, { provides: RequestMarker }>()("groot/RequestObservation") {}

function operationName({ feature, name }: Operation): string {
  return `${feature}_${name}`.replaceAll("-", "_")
}

function execute<E>(operation: Operation, value: unknown, transport: Transport, failure: (fault: Fault.PublicFault) => E) {
  let classified: Fault.PublicFault | undefined
  const safe = Config.pinOperation(Effect.suspend(() => operation.execute(value))).pipe(
    Effect.map(result => operation.contract ? result : ({ result })),
    Effect.catchCause(cause => {
      if (Cause.hasInterruptsOnly(cause)) return Effect.interrupt
      classified = classifyCause(cause, operation.faults ?? [], operation.declaredErrors ?? [])
      if (transport === "mcp" && classified.code === "groot.internal") classified = { ...classified, code: "groot.tool_failed" }
      return Effect.fail(failure(classified))
    })
  )
  const marked = Effect.flatMap(Effect.serviceOption(RequestMarker), marker => {
    if (Option.isSome(marker)) marker.value.ran = true
    return observe(`operation:${operation.feature}/${operation.name}`, transport, safe, () => classified ?? Fault.classify(undefined, [], []))
  })
  return marked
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
      ...(operation.contract?.validationStatus === 422 ? { responses: { ...(visible.responses as Record<string, unknown>), "422": { description: "Invalid request", content: { "application/json": { schema: { type: "object", required: ["code", "message"], properties: { code: { type: "string" }, message: { type: "string" } } } } } } } } : {}),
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
  const options = process.env.GROOT_ENV === "production" ? {} : { openapiPath: "/openapi.json" as const }
  const [first, ...rest] = exposed
  if (!first) return HttpApiBuilder.layer(api, options)

  const exposedApi = api.add(httpGroup(first, Boolean(policy)), ...rest.map(operation => httpGroup(operation, Boolean(policy))))
  const observation = Layer.succeed(RequestObservation, (effect, { group }) => {
    const operation = exposed.find(entry => operationName(entry) === group.identifier)
    return Effect.suspend(() => {
      const marker = { ran: false }
      const guarded = Effect.gen(function* () {
        if (operation && policy) {
          const principal = yield* Effect.serviceOption(Access.Current)
          if (Option.isNone(principal)) return HttpServerResponse.jsonUnsafe({ code: "groot.unauthenticated", message: "Authentication required" }, { status: 401 })
          const decision = yield* Access.authorize(policy, principal.value, [`operation:${operation.feature}/${operation.name}`, ...(operation.dependencies ?? [])])
          if (!decision.allowed) {
            marker.ran = true
            const fault = { code: decision.code, message: decision.message, status: decision.status, outcome: decision.status === 503 ? "failed" as const : "rejected" as const }
            yield* Effect.ignore(observe(`operation:${operation.feature}/${operation.name}`, "http", Effect.fail(decision.code), () => fault))
            return HttpServerResponse.jsonUnsafe({ code: decision.code, message: decision.message }, { status: decision.status })
          }
        }
        return yield* effect
      })
      const validated = operation?.contract?.validationStatus === 422 ? Effect.catch(guarded, error => {
        if (!HttpApiError.HttpApiSchemaError.is(error)) return Effect.fail(error)
        marker.ran = true
        const fault = { code: "groot.invalid_request", message: "Invalid request", status: 422, outcome: "rejected" as const }
        return Effect.as(Effect.ignore(observe(`operation:${operation.feature}/${operation.name}`, "http", Effect.fail(fault.code), () => fault)), HttpServerResponse.jsonUnsafe({ code: fault.code, message: fault.message }, { status: 422 }))
      }) : guarded
      return Effect.onExit(Effect.provideService(validated, RequestMarker, marker), result => {
      if (!operation || marker.ran || Exit.isSuccess(result)) return Effect.void
      const fault = { code: "groot.invalid_request", message: "Invalid request", status: 400, outcome: "rejected" as const }
      return Effect.ignore(observe(`operation:${operation.feature}/${operation.name}`, "http", Effect.fail("groot.invalid_request"), () => fault))
      })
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

function mcpTool(operation: Operation, policy?: Access.Policy, transport: "mcp" | "mcp-stdio" = "mcp") {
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
  const decide = (headers: Readonly<Record<string, string | undefined>>) => {
    if (!policy) return Effect.succeed({ allowed: true, principal: { subject: "local", workspace: "" } } as Access.Decision)
    return Effect.flatMap(Effect.serviceOption(Access.Current), current => Option.isSome(current) ? Access.authorize(policy, current.value, required) : Access.check(policy, credentialsFromHeaders(transport === "mcp-stdio" ? {} : headers, transport, "", false), required))
  }
  const observation = McpServer.middleware<{ provides: RequestMarker | McpDecision }>()((effect, { method, headers }) => Effect.suspend(() => {
    const marker = { ran: false }
    const annotated = Effect.map(effect, result => {
      if (method !== "tools/call" || !result || typeof result !== "object" || !("isError" in result) || result.isError !== true || !("content" in result) || !Array.isArray(result.content)) return result
      const text = result.content.find((entry: unknown) => !!entry && typeof entry === "object" && "type" in entry && entry.type === "text" && "text" in entry)
      if (!text || typeof text.text !== "string") return result
      try {
        const value: unknown = JSON.parse(text.text)
        const code = value === "Internal error" ? "groot.tool_failed" : value && typeof value === "object" && "code" in value && typeof value.code === "string" ? value.code : undefined
        const allowed = new Set(["groot.tool_failed", "groot.unauthenticated", "groot.forbidden", "groot.access_unavailable", ...(operation.declaredErrors ?? [])])
        if (!code || !allowed.has(code)) return result
        const previous = "_meta" in result && result._meta && typeof result._meta === "object" ? result._meta : {}
        return { ...result, _meta: { ...previous, "groot.dev/code": code } } as typeof result
      } catch { return result }
    })
    return Effect.flatMap(decide(headers), decision => Effect.onExit(Effect.provideService(Effect.provideService(annotated, RequestMarker, marker), McpDecision, decision), result => {
      if (method !== "tools/call" || marker.ran || Exit.isSuccess(result)) return Effect.void
      const fault = { code: "groot.invalid_request", message: "Invalid request", status: 400, outcome: "rejected" as const }
      return Effect.ignore(observe(`operation:${operation.feature}/${operation.name}`, "mcp", Effect.fail("groot.invalid_request"), () => fault))
    }))
  }))
  const visibility = McpServer.visibility(({ headers, method }) => method === "tools/call" ? Effect.succeed(true) : Effect.flatMap(decide(headers), decision => transport === "mcp-stdio" && !decision.allowed && decision.status !== 403 ? Effect.fail(new McpSchema.InvalidRequest({ message: "Authentication required" })) : Effect.succeed(decision.allowed)))
  return McpServer.toolkit(toolkit).pipe(
    Layer.provide(visibility.layer),
    Layer.provide(observation.layer),
    Layer.provide(toolkit.toLayer({
      [name]: (payload) => Effect.flatMap(Effect.serviceOption(McpDecision), decision => {
        if (Option.isSome(decision) && !decision.value.allowed) {
          const denied = decision.value
          const fault = { code: denied.code, message: denied.message, status: denied.status, outcome: denied.status === 503 ? "failed" as const : "rejected" as const }
          return Effect.gen(function* () {
            const marker = yield* Effect.serviceOption(RequestMarker)
            if (Option.isSome(marker)) marker.value.ran = true
            yield* Effect.ignore(observe(`operation:${operation.feature}/${operation.name}`, "mcp", Effect.fail(denied.code), () => fault))
            return yield* Effect.fail({ code: denied.code, message: denied.message })
          })
        }
        if (Option.isNone(decision) && policy) return Effect.fail({ code: "groot.unauthenticated", message: "Authentication required" })
        const execution = execute(operation, operation.contract ? payload : (payload as { value: string }).value, "mcp", fault => fault.status === 500 ? "Internal error" as const : { code: fault.code, message: fault.message })
        return Option.isSome(decision) && decision.value.allowed ? Effect.provideService(execution, Access.Current, decision.value.principal) : execution
      })
    }))
  )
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
function admission(policy: Access.Policy | undefined, state: RuntimeState) {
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
    let principal: Access.Principal = { subject: "local", workspace: "" }
    if (policy) {
      const decision = yield* Access.check(policy, credentialsFromHeaders(headers, request.url.startsWith("/mcp") ? "mcp" : "http", peer, proxied), [])
      if (!decision.allowed) return HttpServerResponse.jsonUnsafe({ code: decision.code, message: decision.message }, { status: decision.status })
      principal = decision.principal
    }
    return yield* Effect.provideService(Effect.provideService(effect, HttpIncomingMessage.MaxBodySize, ByteSize.bytes(state.bodyBytes)), Access.Current, principal)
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
    const operationIds = new Set<string>()
    for (const operation of entries) {
      if (!/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(operation.feature) || operation.feature.length > 64 || !/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(operation.name) || operation.name.length > 64) throw new Error("invalid operation identifier")
      const id = `${operation.feature}/${operation.name}/${operation.http ? "http" : ""}/${operation.mcp ? "mcp" : ""}`
      if (operationIds.has(id)) throw new Error("duplicate operation registration")
      operationIds.add(id)
      if (operation.http && operation.contract?.path && reserved(operation.contract.path)) throw new Error("reserved management path")
      Fault.declare(operation.faults ?? [], operation.declaredErrors ?? [])
    }
    if (stdio) {
      if (!profile.mcp) return yield* Effect.fail(new Error("MCP transport is disabled"))
      const registrations = Layer.mergeAll(Layer.empty, ...entries.filter(operation => operation.mcp).map(operation => mcpTool(operation, options.access, "mcp-stdio")))
      return yield* Layer.launch(McpServer.layerStdio({ name: "Groot", version: "1.0.0", protocols: [McpProtocol.v2025_11_25, McpProtocol.v2025_06_18, McpProtocol.v2025_03_26], registrations, onStdinEnd: "drain", maxBufferSize: state.bodyBytes }).pipe(Layer.provide(NodeStdio.layer)))
    }
    const health = HttpRouter.add("GET", "/healthz", HttpServerResponse.jsonUnsafe({ status: "ok" }))
    const notReady = HttpServerResponse.jsonUnsafe({ code: "groot.not_ready", message: "Not ready" }, { status: 503 })
    const ready = HttpRouter.add("GET", "/readyz", Effect.suspend(() => {
      if (state.draining) return Effect.succeed(notReady)
      const checks = Effect.as(Effect.all(options.readiness ?? []), HttpServerResponse.jsonUnsafe({ status: "ready" })).pipe(Effect.catch(() => Effect.succeed(notReady)))
      return Effect.timeoutOrElse(checks, { duration: readyTimeoutMs, orElse: () => Effect.succeed(notReady) })
    }))
    const tools = entries.filter((operation) => operation.mcp).map(operation => mcpTool(operation, options.access))
    const mcp = McpServer.layerHttp({
      name: "Groot",
      version: "1.0.0",
      path: "/mcp",
      protocols: [McpProtocol.v2025_11_25, McpProtocol.v2025_06_18, McpProtocol.v2025_03_26],
      registrations: Layer.mergeAll(Layer.empty, ...tools)
    })
    const customLayers = (options.custom ?? []).flatMap(entry => {
      if (entry.layer) return [entry.layer]
      return (entry.routes ?? []).map(route => HttpRouter.add(route.method, route.path, Effect.gen(function* () {
        if (options.access) {
          const current = yield* Effect.serviceOption(Access.Current)
          if (Option.isNone(current)) return HttpServerResponse.jsonUnsafe({ code: "groot.unauthenticated", message: "Authentication required" }, { status: 401 })
          const decision = yield* Access.authorize(options.access, current.value, [route.operation, ...(route.dependencies ?? [])])
          if (!decision.allowed) return HttpServerResponse.jsonUnsafe({ code: decision.code, message: decision.message }, { status: decision.status })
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
      Layer.mergeAll(health, ready, admission(options.access, state), profile.http ? httpRoutes(entries, options.access, options.name) : Layer.empty, profile.mcp ? mcp : Layer.empty, ...customLayers),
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
