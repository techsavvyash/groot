import { createServer } from "node:http"
import { NodeHttpServer, NodeRuntime } from "@effect/platform-node"
import { Cause, Context, Effect, Exit, Layer, Option, Runtime, Schema } from "effect"
import * as Fault from "./fault.ts"
import * as Access from "./access.ts"
import { observe, classifyCause, type Transport } from "./telemetry.ts"
import type { Scope } from "effect"
import { McpProtocol, McpServer, Tool, Toolkit } from "effect/ai"
import { HttpIncomingMessage, HttpRouter, HttpServerRequest, HttpServerResponse } from "effect/http"
import * as ByteSize from "effect/ByteSize"
import { HttpApi, HttpApiBuilder, HttpApiEndpoint, HttpApiError, HttpApiGroup, HttpApiMiddleware, HttpApiSchema, OpenApi } from "effect/http-api"

export interface Contract { readonly input: Schema.Top & Schema.Codec<unknown, unknown, never, never>; readonly output: Schema.Top & Schema.Codec<unknown, unknown, never, never>; readonly method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE"; readonly path?: `/${string}`; readonly toolName?: string; readonly summary?: string }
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
const PublicFailure = Schema.Union([Schema.Literal("Internal error"), Schema.Struct({ code: Schema.String, message: Schema.String })])
class RequestMarker extends Context.Service<RequestMarker, { ran: boolean }>()("groot/RequestMarker") {}
class RequestObservation extends HttpApiMiddleware.Service<RequestObservation, { provides: RequestMarker }>()("groot/RequestObservation") {}

function operationName({ feature, name }: Operation): string {
  return `${feature}_${name}`.replaceAll("-", "_")
}

function execute<E>(operation: Operation, value: unknown, transport: Transport, failure: (fault: Fault.PublicFault) => E) {
  let classified: Fault.PublicFault | undefined
  const safe = Effect.suspend(() => operation.execute(value)).pipe(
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

function httpGroup(operation: Operation) {
  const id = operationName(operation)
  const method = operation.contract?.method ?? "POST"
  const path = operation.contract?.path ?? `/v1/${operation.feature}/${operation.name}`
  return HttpApiGroup.make(id).add(HttpApiEndpoint.make(method)("execute", path, {
    payload: operation.contract?.input ?? Input,
    success: operation.contract?.output ?? Output,
    error: [PublicInvalid.pipe(HttpApiSchema.status(400)), PublicUnavailable.pipe(HttpApiSchema.status(503)), HttpApiError.InternalServerErrorNoContent]
  }).annotate(OpenApi.Identifier, id).middleware(RequestObservation))
}

function httpRoutes(operations: readonly Operation[], policy?: Access.Policy) {
  const exposed = operations.filter((operation) => operation.http)
  const api = HttpApi.make("Groot").annotate(OpenApi.Title, "Groot").annotate(OpenApi.Version, "1.0.0")
  const options = process.env.GROOT_ENV === "production" ? {} : { openapiPath: "/openapi.json" as const }
  const [first, ...rest] = exposed
  if (!first) return HttpApiBuilder.layer(api, options)

  const exposedApi = api.add(httpGroup(first), ...rest.map(httpGroup))
  const observation = Layer.succeed(RequestObservation, (effect, { group }) => {
    const operation = exposed.find(entry => operationName(entry) === group.identifier)
    return Effect.suspend(() => {
      const marker = { ran: false }
      const guarded = Effect.gen(function* () {
        if (operation && policy) {
          const principal = yield* Effect.serviceOption(Access.Current)
          if (Option.isNone(principal)) return HttpServerResponse.jsonUnsafe({ code: "groot.unauthenticated", message: "Authentication required" }, { status: 401 })
          const decision = yield* Access.authorize(policy, principal.value, [`operation:${operation.feature}/${operation.name}`, ...(operation.dependencies ?? [])])
          if (!decision.allowed) return HttpServerResponse.jsonUnsafe({ code: decision.code, message: decision.message }, { status: decision.status })
        }
        return yield* effect
      })
      return Effect.onExit(Effect.provideService(guarded, RequestMarker, marker), result => {
      if (!operation || marker.ran || Exit.isSuccess(result)) return Effect.void
      const fault = { code: "groot.invalid_request", message: "Invalid request", status: 400, outcome: "rejected" as const }
      return Effect.ignore(observe(`operation:${operation.feature}/${operation.name}`, "http", Effect.fail("groot.invalid_request"), () => fault))
      })
    })
  })
  const handle = (operation: Operation) =>
    HttpApiBuilder.group(exposedApi, operationName(operation), (handlers) =>
      handlers.handle("execute", ({ payload }) =>
        execute(operation, operation.contract ? payload : (payload as { value: string }).value, "http", fault => fault.status === 400 ? new PublicInvalid({ code: fault.code, message: fault.message }) : fault.status === 503 ? new PublicUnavailable({ code: fault.code, message: fault.message }) : new HttpApiError.InternalServerError({}))))
  return HttpApiBuilder.layer(exposedApi, options).pipe(
    Layer.provide([handle(first).pipe(Layer.provide(observation)), ...rest.map(entry => handle(entry).pipe(Layer.provide(observation)))])
  )
}

function mcpTool(operation: Operation, policy?: Access.Policy) {
  const name = operation.contract?.toolName ?? operationName(operation)
  const toolkit = Toolkit.make(Tool.make(name, {
    description: operation.contract?.summary ?? `Run ${operation.feature} ${operation.name}`,
    parameters: operation.contract?.input ?? Input,
    success: operation.contract?.output ?? Output,
    failure: PublicFailure
  }))
  const observation = McpServer.middleware<{ provides: RequestMarker }>()((effect, { method }) => Effect.suspend(() => {
    const marker = { ran: false }
    return Effect.onExit(Effect.provideService(effect, RequestMarker, marker), result => {
      if (method !== "tools/call" || marker.ran || Exit.isSuccess(result)) return Effect.void
      const fault = { code: "groot.invalid_request", message: "Invalid request", status: 400, outcome: "rejected" as const }
      return Effect.ignore(observe(`operation:${operation.feature}/${operation.name}`, "mcp", Effect.fail("groot.invalid_request"), () => fault))
    })
  }))
  const visibility = McpServer.visibility(({ headers }) => {
    if (!policy) return Effect.succeed(true)
    const credentials = credentialsFromHeaders(headers, "mcp", "", false)
    const required = [`operation:${operation.feature}/${operation.name}`, ...(operation.dependencies ?? [])]
    return Effect.flatMap(Effect.serviceOption(Access.Current), current => Effect.map(Option.isSome(current) ? Access.authorize(policy, current.value, required) : Access.check(policy, credentials, required), decision => decision.allowed))
  })
  return McpServer.toolkit(toolkit).pipe(
    Layer.provide(visibility.layer),
    Layer.provide(observation.layer),
    Layer.provide(toolkit.toLayer({
      [name]: (payload) => execute(operation, operation.contract ? payload : (payload as { value: string }).value, "mcp", fault => fault.status === 500 ? "Internal error" as const : { code: fault.code, message: fault.message })
    }))
  )
}

function credentialsFromHeaders(headers: Readonly<Record<string, string | undefined>>, transport: "http" | "mcp", peer: string, proxied: boolean): Access.Credentials {
  const match = /^Bearer\s+(\S+)$/i.exec(headers.authorization ?? "")
  return { bearer: match?.[1] ?? "", requestedWorkspace: headers["x-groot-workspace"] ?? "", transport, peer, proxied }
}
function localHost(host: string): boolean {
  const clean = host.replace(/^\[([^\]]+)\](?::\d+)?$/, "$1").replace(/:\d+$/, "").toLowerCase()
  return clean === "localhost" || clean === "::1" || clean === "127.0.0.1" || clean.startsWith("127.") || clean === "::ffff:127.0.0.1"
}
function admission(policy: Access.Policy | undefined) {
  let inflight = 0
  return HttpRouter.middleware<{ provides: Access.Current }>()(effect => Effect.gen(function* () {
    const request = yield* HttpServerRequest.HttpServerRequest
    if (request.url === "/healthz" || request.url === "/readyz") return yield* Effect.provideService(effect, Access.Current, { subject: "health", workspace: "" })
    if (inflight >= 128) return HttpServerResponse.jsonUnsafe({ code: "groot.busy", message: "Too many requests" }, { status: 429 })
    const headers = request.headers, peer = Option.getOrUndefined(request.peerAddress) ?? ""
    const proxied = Object.keys(headers).some(key => key === "forwarded" || key === "via" || key === "x-real-ip" || key.startsWith("x-forwarded-"))
    const length = Number(headers["content-length"] ?? 0)
    if (Number.isFinite(length) && length > 1048576) return HttpServerResponse.jsonUnsafe({ code: "groot.invalid_request", message: "Request body too large" }, { status: 413 })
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
    inflight++
    return yield* Effect.ensuring(Effect.provideService(Effect.provideService(effect, HttpIncomingMessage.MaxBodySize, ByteSize.bytes(1048576)), Access.Current, principal), Effect.sync(() => { inflight-- }))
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
export function run(operations: readonly Operation[] | Effect.Effect<readonly Operation[] | Startup, unknown, Scope.Scope>, options: { readonly telemetry?: Layer.Layer<unknown, never, never>; readonly access?: Access.Policy | undefined } = {}): void {
  const program = Effect.scoped(Effect.gen(function* () {
    const address = listenAddress(process.env.GROOT_ADDR || "127.0.0.1:8080")
    if (!options.access && address.host && !localHost(address.host)) return yield* Effect.fail(new Error("non-loopback listener requires an access policy"))
    if (options.access && (typeof options.access.authenticate !== "function" || typeof options.access.authorize !== "function")) return yield* Effect.fail(new Error("invalid access policy"))
    const started = Effect.isEffect(operations) ? yield* operations : operations
    const profile: Startup = Array.isArray(started) ? { operations: started, http: true, mcp: true } : started as Startup
    const entries = profile.operations
    const operationIds = new Set<string>()
    for (const operation of entries) {
      if (!/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(operation.feature) || operation.feature.length > 64 || !/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(operation.name) || operation.name.length > 64) throw new Error("invalid operation identifier")
      const id = `${operation.feature}/${operation.name}/${operation.http ? "http" : ""}/${operation.mcp ? "mcp" : ""}`
      if (operationIds.has(id)) throw new Error("duplicate operation registration")
      operationIds.add(id)
      Fault.declare(operation.faults ?? [], operation.declaredErrors ?? [])
    }
    const health = HttpRouter.add("GET", "/healthz", HttpServerResponse.jsonUnsafe({ status: "ok" }))
    const ready = HttpRouter.add("GET", "/readyz", HttpServerResponse.jsonUnsafe({ status: "ready" }))
    const tools = entries.filter((operation) => operation.mcp).map(operation => mcpTool(operation, options.access))
    const mcp = McpServer.layerHttp({
      name: "Groot",
      version: "1.0.0",
      path: "/mcp",
      protocols: [McpProtocol.v2025_11_25, McpProtocol.v2025_06_18, McpProtocol.v2025_03_26],
      registrations: Layer.mergeAll(Layer.empty, ...tools)
    })
    yield* Layer.launch(HttpRouter.serve(
      Layer.mergeAll(health, ready, admission(options.access), profile.http ? httpRoutes(entries, options.access) : Layer.empty, profile.mcp ? mcp : Layer.empty),
      { disableLogger: true }
    ).pipe(Layer.provide(NodeHttpServer.layer(createServer, address))))
  }))
  NodeRuntime.runMain(options.telemetry ? Effect.provide(program, options.telemetry) : program, {
    teardown: (exit, onExit) => {
      if (Exit.isFailure(exit) && Cause.hasInterruptsOnly(exit.cause)) onExit(0)
      else Runtime.defaultTeardown(exit, onExit)
    }
  })
}

/** Export contracts from the same native Effect schemas used by the live host. */
export function exportContracts(operations: readonly Operation[]) {
  const schema = (value: Schema.Constraint) => {
    const document = Schema.toJsonSchemaDocument(value, { onExcessProperty: "ignore" })
    return Object.keys(document.definitions).length ? { ...document.schema, $defs: document.definitions } : document.schema
  }
  return {
    openapi: (() => {
      const api = HttpApi.make("Groot").annotate(OpenApi.Title, "Groot").annotate(OpenApi.Version, "1.0.0")
      const [first, ...rest] = operations.filter(operation => operation.http)
      return first ? OpenApi.fromApi(api.add(httpGroup(first), ...rest.map(httpGroup))) : OpenApi.fromApi(api)
    })(),
    tools: { tools: operations.filter(operation => operation.mcp).map(operation => ({
      name: operation.contract?.toolName ?? operationName(operation), description: operation.contract?.summary ?? `Run ${operation.feature} ${operation.name}`,
      inputSchema: schema(operation.contract?.input ?? Input), outputSchema: schema(operation.contract?.output ?? Output),
      annotations: { readOnlyHint: false, destructiveHint: true, idempotentHint: false, openWorldHint: true }
    })) }
  }
}

/** Construct a schema-checked native operation while preserving its input and output types. */
export function operation<I extends Contract["input"], O extends Contract["output"]>(declaration: Omit<Operation<Schema.Schema.Type<I>, Schema.Schema.Type<O>>, "contract"> & { readonly contract: Omit<Contract, "input" | "output"> & { readonly input: I; readonly output: O } }): Operation<Schema.Schema.Type<I>, Schema.Schema.Type<O>> {
  return Object.freeze({ ...declaration, contract: Object.freeze({ ...declaration.contract }) })
}
