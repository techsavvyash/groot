import { createServer, IncomingMessage } from "node:http"
import { NodeHttpServer, NodeRuntime, NodeStdio } from "@effect/platform-node"
import { Cause, Context, Deferred, Effect, Exit, Layer, Logger, Option, Runtime, Schema, SchemaAST, SchemaGetter, SchemaIssue, Stdio, Stream } from "effect"
import * as Fault from "./fault.ts"
import { integerInputFields, mcpIntegerGuard } from "./json-integers.ts"
import { guardMcpFrames } from "./mcp-frames.ts"
import { maxHttpSessions, sessionOwner, SessionOwners } from "./mcp-sessions.ts"
import { documentAccess, operationAccess, publicErrors, toolContractMeta, type AccessContractOptions, type PublicErrorContract } from "./contract-public.ts"
import * as Access from "./access.ts"
import { BrowserSession, cookieCredential, discovery, metadataPath, metadataURL } from "./access-http.ts"
import * as Config from "./config.ts"
import { stdioEnabled } from "./project.ts"
import { observe, classifyCause, type Transport } from "./telemetry.ts"
import type { Scope } from "effect"
import type { CustomTransport } from "./transports.ts"
import type { HttpMiddleware } from "effect/http/HttpMiddleware"
import { corsSnapshot, routeLimitsSnapshot, type HttpCors, type CorsSnapshot } from "./http-options.ts"
import { McpProtocol, McpSchema, McpServer, Tool, Toolkit } from "effect/ai"
import { FindMyWay, Headers, HttpEffect, HttpIncomingMessage, HttpRouter, HttpServerError, HttpServerRequest, HttpServerResponse } from "effect/http"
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
const PublicDetails = Schema.optionalKey(Schema.Record(Schema.String, Schema.Union([Schema.String, Schema.Number, Schema.Boolean])))
class PublicInvalid extends Schema.TaggedError<PublicInvalid>()("PublicInvalid", { code: Schema.String, message: Schema.String, details: PublicDetails }, { httpApiStatus: 400 }) {}
class PublicUnavailable extends Schema.TaggedError<PublicUnavailable>()("PublicUnavailable", { code: Schema.String, message: Schema.String, details: PublicDetails }, { httpApiStatus: 503 }) {}
class PublicNotFound extends Schema.TaggedError<PublicNotFound>()("PublicNotFound", { code: Schema.String, message: Schema.String, details: PublicDetails }, { httpApiStatus: 404 }) {}
class PublicConflict extends Schema.TaggedError<PublicConflict>()("PublicConflict", { code: Schema.String, message: Schema.String, details: PublicDetails }, { httpApiStatus: 409 }) {}
class PublicPreconditionFailed extends Schema.TaggedError<PublicPreconditionFailed>()("PublicPreconditionFailed", { code: Schema.String, message: Schema.String, details: PublicDetails }, { httpApiStatus: 412 }) {}
class PublicInternal extends Schema.TaggedError<PublicInternal>()("PublicInternal", { code: Schema.String, message: Schema.String, details: PublicDetails }, { httpApiStatus: 500 }) {}
const PublicBody = Schema.Struct({ code: Schema.String, message: Schema.String, details: PublicDetails })
const InvalidResponse = PublicBody.pipe(Schema.decodeTo(PublicInvalid, { decode: SchemaGetter.transform(value => ({ ...value, _tag: "PublicInvalid" as const })), encode: SchemaGetter.transform(({ code, message, details }) => ({ code, message, ...(details ? { details } : {}) })) }), HttpApiSchema.status(400))
const UnavailableResponse = PublicBody.pipe(Schema.decodeTo(PublicUnavailable, { decode: SchemaGetter.transform(value => ({ ...value, _tag: "PublicUnavailable" as const })), encode: SchemaGetter.transform(({ code, message, details }) => ({ code, message, ...(details ? { details } : {}) })) }), HttpApiSchema.status(503))
const NotFoundResponse = PublicBody.pipe(Schema.decodeTo(PublicNotFound, { decode: SchemaGetter.transform(value => ({ ...value, _tag: "PublicNotFound" as const })), encode: SchemaGetter.transform(({ code, message, details }) => ({ code, message, ...(details ? { details } : {}) })) }), HttpApiSchema.status(404))
const ConflictResponse = PublicBody.pipe(Schema.decodeTo(PublicConflict, { decode: SchemaGetter.transform(value => ({ ...value, _tag: "PublicConflict" as const })), encode: SchemaGetter.transform(({ code, message, details }) => ({ code, message, ...(details ? { details } : {}) })) }), HttpApiSchema.status(409))
const PreconditionFailedResponse = PublicBody.pipe(Schema.decodeTo(PublicPreconditionFailed, { decode: SchemaGetter.transform(value => ({ ...value, _tag: "PublicPreconditionFailed" as const })), encode: SchemaGetter.transform(({ code, message, details }) => ({ code, message, ...(details ? { details } : {}) })) }), HttpApiSchema.status(412))
const InternalResponse = PublicBody.pipe(Schema.decodeTo(PublicInternal, { decode: SchemaGetter.transform(value => ({ ...value, _tag: "PublicInternal" as const })), encode: SchemaGetter.transform(({ code, message, details }) => ({ code, message, ...(details ? { details } : {}) })) }), HttpApiSchema.status(500))
const PublicFailure = Schema.Union([Schema.Literal("Internal error"), Schema.Struct({ code: Schema.String, message: Schema.String, details: PublicDetails })])
type ToolDecision = (Access.Decision & { readonly anonymous?: true }) | { readonly allowed: true; readonly principal: undefined }
class McpAccess extends Context.Service<McpAccess, Effect.Effect<ToolDecision>>()("groot/McpAccess") {}
class RequestMarker extends Context.Service<RequestMarker, { ran: boolean; fault?: Fault.PublicFault }>()("groot/RequestMarker") {}
class RequestObservation extends HttpApiMiddleware.Service<RequestObservation, { provides: RequestMarker }>()("groot/RequestObservation") {}

function requiredOperations(operation: Operation): string[] {
  return ["operation:" + operation.feature + "/" + operation.name, ...(operation.dependencies ?? [])]
}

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

type FieldIssue = { readonly path: string; readonly message: "Invalid value" }
// Issue paths can include user-supplied excess keys; only emit paths that
// resolve through explicit schema properties or array positions.
function validationFields(schema: Contract["input"], issue: SchemaIssue.Issue): FieldIssue[] {
  const found = new Set<string>()
  function known(path: readonly PropertyKey[]): string | undefined {
    let ast = SchemaAST.toEncoded(schema.ast)
    let result = ""
    for (const part of path) {
      if (ast._tag === "Objects" && typeof part === "string" && /^[A-Za-z_][A-Za-z0-9_-]*$/.test(part)) {
        const field = ast.propertySignatures.find(field => field.name === part)
        if (!field) return undefined
        ast = field.type
        result += (result ? "." : "") + part
      } else if (ast._tag === "Arrays" && typeof part === "number" && Number.isSafeInteger(part) && part >= 0 && part < 1000000) {
        const element = ast.elements[part] ?? (ast.rest.length === 1 ? ast.rest[0] : undefined)
        if (!element) return undefined
        ast = element
        result += `[${part}]`
      } else return undefined
    }
    return result && result.length <= 160 ? result : undefined
  }
  let visited = 0
  function visit(node: SchemaIssue.Issue, path: readonly PropertyKey[], depth: number) {
    if (depth > 32 || visited++ >= 4096) return
    if (node._tag === "Pointer") return visit(node.issue, [...path, ...node.path], depth + 1)
    if ((node._tag === "Composite" || node._tag === "AnyOf") && node.issues.length) { for (const child of node.issues) visit(child, path, depth + 1); return }
    if (node._tag === "Filter" || node._tag === "Encoding") return visit(node.issue, path, depth + 1)
    if (node._tag === "UnexpectedKey") return
    const field = known(path)
    if (field) {
      found.add(field)
      if (found.size > 32) found.delete([...found].sort().at(-1)!)
    }
  }
  visit(issue, [], 0)
  return [...found].sort().map(path => ({ path, message: "Invalid value" as const }))
}

function validationResponses(method: string, validationStatus?: 422) {
  const statuses = validationStatus === 422 ? (method === "GET" || method === "DELETE" ? [422] : [400, 413, 415, 422]) : [400]
  const schema = {
    type: "object", additionalProperties: false, required: ["code", "message"],
    properties: { code: { type: "string" }, message: { type: "string" }, details: { type: "object", additionalProperties: { anyOf: [{ type: "string" }, { type: "number" }, { type: "boolean" }] } }, fields: { type: "array", items: { type: "object", additionalProperties: false, required: ["path", "message"], properties: { path: { type: "string" }, message: { type: "string" } } } } }
  }
  return Object.fromEntries(statuses.map(status => [String(status), {
    description: status === 413 ? "Request body too large" : "Invalid request",
    content: { "application/json": { schema } }
  }]))
}

// Keep the host's generic response (validation, access and undetailed faults)
// while preventing it from accepting an incomplete detailed fault code.
function detailedFaultResponses(responses: Record<string, unknown>, declared: readonly PublicErrorContract[]): Record<string, unknown> {
  const result = { ...responses }
  const statuses = new Set(declared.filter(entry => entry.details && Object.keys(entry.details).length).map(entry => entry.status))
  for (const status of statuses) {
    const entries = declared.filter(entry => entry.status === status && entry.details && Object.keys(entry.details).length)
    const response = result[String(status)] as Record<string, unknown> | undefined
    const content = response?.content as Record<string, unknown> | undefined
    const json = content?.["application/json"] as Record<string, unknown> | undefined
    if (!response || !content || !json || !json.schema) continue
    const generic = { allOf: [json.schema, { not: { type: "object", required: ["code"], properties: { code: { enum: entries.map(entry => entry.code) } } } }] }
    const variants = entries.map(entry => {
      const details = entry.details!
      const keys = Object.keys(details).sort()
      return {
        type: "object", additionalProperties: false, required: ["code", "message", "details"],
        properties: {
          code: { type: "string", const: entry.code }, message: { type: "string" },
          details: { type: "object", additionalProperties: false, required: keys,
            properties: Object.fromEntries(keys.map(key => [key, { type: details[key] }])) },
        },
      }
    })
    result[String(status)] = { ...response, content: { ...content, "application/json": { ...json, schema: { oneOf: [generic, ...variants] } } } }
  }
  return result
}

function liveAccessOptions(policy: Access.Policy | undefined, operations: readonly Operation[]): AccessContractOptions {
  if (!policy) return {}
  const transport = Access.transport(policy)
  return {
    publicOperations: [...new Set(operations.flatMap(operation => [`operation:${operation.feature}/${operation.name}`, ...(operation.dependencies ?? [])]))].filter(id => Access.isPublic(policy, [id])),
    ...(transport.sessionCookie ? { sessionCookieName: transport.sessionCookie.name } : {}),
    ...(transport.mcpResource ? { mcpResource: transport.mcpResource.resource } : {}),
  }
}

function httpGroup(operation: Operation, protectedAccess: boolean, accessOptions: AccessContractOptions = {}) {
  const id = operationName(operation)
  const method = operation.contract?.method ?? "POST"
  const path = operation.contract?.path ?? `/v1/${operation.feature}/${operation.name}`
  const declared = publicErrors(operation.faults ?? [], operation.declaredErrors ?? [])
  const invalid = InvalidResponse
  const unavailable = UnavailableResponse
  const error = [
    ...(declared.some(entry => entry.status === 400) ? [invalid] : []),
    ...(declared.some(entry => entry.status === 503) ? [unavailable] : []),
    ...(declared.some(entry => entry.status === 404) ? [NotFoundResponse] : []),
    ...(declared.some(entry => entry.status === 409) ? [ConflictResponse] : []),
    ...(declared.some(entry => entry.status === 412) ? [PreconditionFailedResponse] : []),
    InternalResponse,
  ]
  let endpoint = HttpApiEndpoint.make(method)("execute", path, {
    ...(["GET", "DELETE"].includes(method) ? { query: operation.contract?.input ?? Input } : { payload: operation.contract?.input ?? Input }),
    success: operation.contract?.output ?? Output,
    error,
  }).annotate(OpenApi.Identifier, operation.contract?.operationId ?? id).middleware(RequestObservation)
  const parseOptions = { errors: "all" as const, onExcessProperty: operation.contract?.strictInput ? "error" as const : "ignore" as const }
  endpoint = endpoint.annotate(HttpApi.PayloadParseOptions, parseOptions).annotate(HttpApi.QueryParseOptions, parseOptions)
  if (operation.contract?.summary) endpoint = endpoint.annotate(OpenApi.Summary, operation.contract.summary)
  endpoint = endpoint.annotate(OpenApi.Transform, spec => {
    const visible = protectedAccess ? operationAccess(spec, [`operation:${operation.feature}/${operation.name}`, ...(operation.dependencies ?? [])].every(id => accessOptions.publicOperations?.includes(id)), accessOptions) : spec
    return {
      ...visible,
      ...(declared.length ? { "x-groot-errors": declared } : {}),
      responses: detailedFaultResponses({ ...(visible.responses as Record<string, unknown>), ...validationResponses(method, operation.contract?.validationStatus) }, declared),
    }
  })
  return HttpApiGroup.make(id).add(endpoint)
}

function businessAPI(protectedAccess: boolean, name = "Groot", accessOptions: AccessContractOptions = {}) {
  const api = HttpApi.make("Groot").annotate(OpenApi.Title, name).annotate(OpenApi.Version, "1.0.0")
  return protectedAccess ? api.annotate(OpenApi.Transform, spec => documentAccess(spec, accessOptions)) : api
}

function httpRoutes(operations: readonly Operation[], policy?: Access.Policy, name?: string) {
  const exposed = operations.filter((operation) => operation.http)
  const accessOptions = liveAccessOptions(policy, operations)
  const api = businessAPI(Boolean(policy), name, accessOptions)
  // A session for one operation does not grant access to the full API
  // inventory. Protected hosts publish their specification through the CLI.
  const options = policy || process.env.GROOT_ENV === "production" ? {} : { openapiPath: "/openapi.json" as const }
  const [first, ...rest] = exposed
  if (!first) return HttpApiBuilder.layer(api, options)

  const exposedApi = api.add(httpGroup(first, Boolean(policy), accessOptions), ...rest.map(operation => httpGroup(operation, Boolean(policy), accessOptions)))
  const integerChecks = new Map(exposed.flatMap(entry => entry.contract?.validationStatus === 422
    ? [[entry, integerInputFields(entry.contract.input)] as const] : []))
  const byGroup = new Map(exposed.map(operation => [operationName(operation), operation]))
  const observation = Layer.succeed(RequestObservation, (effect, { group }) => {
    const operation = byGroup.get(group.identifier)
    if (!operation) throw new Error("unregistered HTTP group")
    return Effect.suspend(() => {
      const marker: RequestMarker["Service"] = { ran: false }
      const reject = (status: 400 | 413 | 415 | 422, fields: FieldIssue[] = []) => {
        const fault = { code: "groot.invalid_request", message: status === 413 ? "Request body too large" : "Invalid request", status, outcome: "rejected" as const }
        marker.fault = fault
        return Effect.succeed(HttpServerResponse.jsonUnsafe({ code: fault.code, message: fault.message, ...(fields.length ? { fields } : {}) }, { status }))
      }
      const guarded = Effect.gen(function* () {
        if (policy && !Access.isPublic(policy, requiredOperations(operation))) {
          const principal = yield* Effect.serviceOption(Access.Current)
          if (Option.isNone(principal)) {
            marker.fault = { code: "groot.unauthenticated", message: "Authentication required", status: 401, outcome: "rejected" }
            return accessFailure({ allowed: false, status: 401, code: marker.fault.code, message: marker.fault.message })
          }
          const decision = yield* Access.authorize(policy, principal.value, requiredOperations(operation))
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
          const integerCheck = integerChecks.get(operation)?.(body)
          if (integerCheck && !integerCheck.valid) {
            // The lexical integer guard catches numbers JSON.parse rounds away.
            // Decode the same body to collect other independent schema errors.
            let input: unknown
            try { input = JSON.parse(body) } catch { return yield* reject(422) }
            const other = yield* Effect.match(Schema.decodeUnknownEffect(operation.contract.input, { errors: "all", onExcessProperty: operation.contract.strictInput ? "error" : "ignore" })(input), {
              onFailure: failure => validationFields(operation.contract!.input, failure.issue),
              onSuccess: () => [] as FieldIssue[],
            })
            const fields = [...new Set([...integerCheck.fields, ...other.map(field => field.path)])].sort().slice(0, 32).map(path => ({ path, message: "Invalid value" as const }))
            return yield* reject(422, fields)
          }
          // Reuse the bounded body when Effect applies the native schema.
          const normalized = request.modify({ headers: Headers.set(request.headers, "content-type", "application/json") })
          const captured = new Proxy(normalized, { get(target, property) {
            return property === "text" ? Effect.succeed(body) : Reflect.get(target, property, target)
          } })
          return yield* Effect.provideService(effect, HttpServerRequest.HttpServerRequest, captured)
        }
        return yield* effect
      })
      const validated = Effect.catch(guarded, error => {
        if (!HttpApiError.HttpApiSchemaError.is(error)) return Effect.fail(error)
        if (error.kind === "Body" || error.kind === "ResponseHeaders") {
          marker.fault = { code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" }
          return Effect.succeed(HttpServerResponse.jsonUnsafe({ code: "groot.internal", message: "Internal error" }, { status: 500 }))
        }
        const issue = error.cause.issue
        const malformed = error.kind === "Payload" && issue._tag === "InvalidValue" && issue.annotations?.message === "Expected a valid JSON body"
        return reject(malformed || operation.contract?.validationStatus !== 422 ? 400 : 422, malformed ? [] : validationFields(operation.contract?.input ?? Input, issue))
      })
      const isolated = Access.isPublic(policy, requiredOperations(operation))
        ? Effect.updateContext(validated, (ctx: Context.Context<RequestMarker>) => Context.omit(Access.Current)(ctx))
        : validated
      const provided = Effect.provideService(isolated, RequestMarker, marker)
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
        return execute(operation, operation.contract ? input : (input as { value: string }).value, "http", fault => fault.status === 400 ? new PublicInvalid(fault) : fault.status === 404 ? new PublicNotFound(fault) : fault.status === 409 ? new PublicConflict(fault) : fault.status === 412 ? new PublicPreconditionFailed(fault) : fault.status === 503 ? new PublicUnavailable(fault) : new PublicInternal(fault)) }))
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

// Access.check creates a fresh immutable principal for each HTTP request.
// Reuse a successful OAuth preflight only for the exact tool on that request.
const approvedOAuthCalls = new WeakMap<Access.Principal, string>()

function mcpTool(operation: Operation, policy: Access.Policy | undefined, publicTools: boolean, transport: "mcp" | "mcp-stdio" = "mcp", stdioAuth?: WeakMap<object, Effect.Effect<Access.Decision>>) {
  const name = operation.contract?.toolName ?? operationName(operation)
  const tool = Tool.make(name, {
    description: operation.contract?.summary ?? `Run ${operation.feature} ${operation.name}`,
    parameters: mcpParameters(operation.contract?.input),
    success: operation.contract?.output ?? Output,
    failure: PublicFailure
  })
  const meta = toolContractMeta(publicErrors(operation.faults ?? [], operation.declaredErrors ?? []), Boolean(policy), `operation:${operation.feature}/${operation.name}`, liveAccessOptions(policy, [operation]), operation.dependencies)
  const readable = operation.contract?.readOnly === undefined ? tool : tool.annotate(Tool.Readonly, operation.contract.readOnly)
  const annotated = operation.contract?.strictInput ? readable.annotate(Tool.Strict, true) : readable
  const toolkit = Toolkit.make(meta ? annotated.annotate(Tool.Meta, meta) : annotated)
  const required = requiredOperations(operation)
  const decide = (requestContext: object): Effect.Effect<ToolDecision> => {
    if (!policy) return Effect.succeed({ allowed: true, principal: { subject: "local", workspace: "" } } as const)
    if (Access.isPublic(policy, required)) return Effect.succeed({ allowed: true, principal: undefined } as const)
    return Effect.flatMap(Effect.serviceOption(Access.Current), current => {
      if (Option.isSome(current)) {
        if (approvedOAuthCalls.get(current.value) === name) return Effect.succeed({ allowed:true, principal:current.value } as const)
        return Access.authorize(policy, current.value, required)
      }
      // HTTP admission owns credentials. Never re-authenticate from RPC metadata.
      if (transport !== "mcp-stdio" || !stdioAuth) return Effect.succeed({
        anonymous: true, allowed: false, status: 401, code: "groot.unauthenticated", message: "Authentication required",
      } as const)
      const credentials = credentialsFromHeaders({}, transport, "", false)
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
        decision.allowed ? Access.authorize(policy, decision.principal, required) : Effect.succeed({ ...decision, anonymous:true } as const)))
    })
  }
  // Middleware results are opaque. Adapt the typed registration instead so
  // the SDK still owns discovery, decoding, output encoding and the protocol.
  // Only evaluate this check when a tool is called. Discovery already has
  // its own visibility check and must not authorize each listed tool twice.
  const authorization = McpServer.middleware<{ provides: McpAccess }>()((effect, { requestContext }) =>
    Effect.provideService(effect, McpAccess, decide(requestContext)))
  const registration = Layer.updateService(McpServer.McpServer, server => ({
    ...server,
    addTool: entry => server.addTool({
      ...entry,
      handle: payload => Effect.suspend(() => {
        const marker: RequestMarker["Service"] = { ran: false }
        const failed: Fault.PublicFault = { code: "groot.tool_failed", message: "Internal error", status: 500, outcome: "failed" }
        const reject = (fault: Fault.PublicFault, fields: FieldIssue[] = []) => {
          marker.fault = fault
          return Effect.succeed(new McpSchema.CallToolResult({
            isError: true, _meta: { "groot.dev/code": fault.code, ...(fields.length ? { "groot.dev/fields": fields } : {}) },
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
          const handle = entry.handle(payload)
          const scoped = access.principal ? Effect.provideService(handle, Access.Current, access.principal)
            : Effect.updateContext(handle, (ctx: Context.Context<McpSchema.McpRequestContext>) => Context.omit(Access.Current)(ctx))
          const result = yield* scoped.pipe(
            Effect.provideService(RequestMarker, marker),
            Effect.catchTag("InvalidParams", error => {
              if (marker.ran) return Effect.fail(error)
              return Effect.flatMap(Effect.match(Schema.decodeUnknownEffect(operation.contract?.input ?? Input, { errors: "all", onExcessProperty: operation.contract?.strictInput ? "error" : "ignore" })(payload), {
                onFailure: failure => validationFields(operation.contract?.input ?? Input, failure.issue),
                onSuccess: () => [] as FieldIssue[],
              }), fields => reject({ code: "groot.invalid_request", message: "Invalid request", status: 400, outcome: "rejected" }, fields))
            })
          )
          if (!(result instanceof McpSchema.CallToolResult) || !result.isError) return result
          // An encoder failure can turn a successful handler into a failed call.
          if (!marker.fault) return yield* reject(failed)
          return new McpSchema.CallToolResult({ ...result, _meta: { ...result._meta, "groot.dev/code": marker.fault.code, ...(marker.fault.details ? { "groot.dev/details": marker.fault.details } : {}) } })
        })
        return observe(`operation:${operation.feature}/${operation.name}`, "mcp", invoke, () => failed, () => marker.fault)
      })
    })
  }))
  const visibility = McpServer.visibility(({ method, requestContext }) => {
    if (method === "tools/call") return Effect.succeed(true)
    return Effect.flatMap(decide(requestContext), (decision): Effect.Effect<boolean, McpSchema.InvalidRequest | McpSchema.InternalError> => {
      if (decision.allowed || decision.status === 403 || publicTools && decision.status === 401 && decision.anonymous) return Effect.succeed(decision.allowed)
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
        "mcp", fault => fault.status === 500 ? "Internal error" as const : { code: fault.code, message: fault.message, ...(fault.details ? { details: fault.details } : {}) })
    }))
  )
}

function accessFailure(decision: Extract<Access.Decision, { allowed: false }>, resource?: Access.MCPResource) {
  const challenge = decision.status === 401 ? "Bearer" :
    decision.insufficientScope && resource ? 'Bearer error="insufficient_scope",' : undefined
  const headers = challenge ? { "www-authenticate": resource ? challenge + ' resource_metadata="' + metadataURL(resource) + '"' : challenge } : {}
  return HttpServerResponse.jsonUnsafe({ code: decision.code, message: decision.message }, {status: decision.status, headers})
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
type RouteRule = { readonly guest: boolean; readonly bodyBytes: number; readonly requestTimeoutMs: number; readonly operation?: string | undefined }
function withVary(response: HttpServerResponse.HttpServerResponse, ...values: string[]) {
  const current = response.headers.vary ?? ""
  const parts = current.split(",").map(value => value.trim()).filter(Boolean)
  if (!parts.includes("*")) for (const value of values) if (!parts.some(part => part.toLowerCase() === value.toLowerCase())) parts.push(value)
  return parts.length ? HttpServerResponse.setHeader(response, "vary", parts.join(", ")) : response
}
function corsHeaders(response: HttpServerResponse.HttpServerResponse, cors: CorsSnapshot, origin: string, preflight: boolean, requestedMethod?: string, requestedHeaders: readonly string[] = []) {
  let result = HttpServerResponse.setHeader(response, "access-control-allow-origin", origin)
  if (cors.allowCredentials) result = HttpServerResponse.setHeader(result, "access-control-allow-credentials", "true")
  if (preflight) {
    result = HttpServerResponse.setHeader(result, "access-control-allow-methods", requestedMethod!)
    if (requestedHeaders.length) result = HttpServerResponse.setHeader(result, "access-control-allow-headers", [...new Set(requestedHeaders)].map(name => name.split("-").map(part => part ? part[0]!.toUpperCase() + part.slice(1) : "").join("-")).join(", "))
    if (cors.maxAgeSeconds) result = HttpServerResponse.setHeader(result, "access-control-max-age", String(cors.maxAgeSeconds))
  } else if (cors.exposedHeaders.length) result = HttpServerResponse.setHeader(result, "access-control-expose-headers", cors.exposedHeaders.join(", "))
  return result
}
const mcpRoute = FindMyWay.make<boolean>()
mcpRoute.on(["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"], "/mcp", true)
function admission(policy: Access.Policy | undefined, state: RuntimeState, profile: Startup, publicTools: boolean,
  custom: readonly CustomTransport[], guard?: (text: string) => string, cors?: CorsSnapshot, middlewares: readonly HttpMiddleware[] = [], overrides: NonNullable<Access.Limits["httpRoutes"]> = {}) {
  const { sessionCookie, mcpResource } = Access.transport(policy)
  const resource = profile.mcp ? mcpResource : undefined
  const tools = new Map(profile.operations.filter(op => op.mcp)
    .map(op => [op.contract?.toolName ?? operationName(op), requiredOperations(op)] as const))
  // Only explicit public routes can skip authentication. The native HTTP group
  // and custom handler also check their own full set of required operations.
  // Register protected paths as well so a public parameter such as /:id
  // cannot outrank a more specific, protected literal such as /me.
  const routes = FindMyWay.make<RouteRule>()
  const prefixes: Array<[string, `/${string}`, RouteRule]> = []
  const registered = new Set<string>()
  function register(method: string, path: `/${string}`, guest: boolean, operation?: string) {
    const key = method + " " + path
    registered.add(key)
    const override = overrides[key]
    const rule: RouteRule = {
      guest,
      bodyBytes: override?.bodyBytes ?? state.bodyBytes,
      requestTimeoutMs: override?.requestTimeoutMs ?? state.requestTimeoutMs,
      ...(operation ? { operation } : {}),
    }
    routes.on(method, path, rule)
    if (path.endsWith("/*")) prefixes.push([method, (path.slice(0,-2) || "/") as `/${string}`, rule])
  }
  for (const op of profile.operations) {
    if (profile.http && op.http) {
      const path = op.contract?.path ?? ("/v1/" + op.feature + "/" + op.name) as `/${string}`
      register(op.contract?.method ?? "POST", path, Access.isPublic(policy, requiredOperations(op)), `operation:${op.feature}/${op.name}`)
    }
  }
  for (const transport of custom) {
    for (const route of transport.routes ?? []) {
      register(route.method, route.path, Access.isPublic(policy, [route.operation, ...(route.dependencies ?? [])]))
    }
  }
  // HttpRouter also serves a bare wildcard prefix. Install these last so
  // explicit routes keep precedence, including equivalent parameter patterns.
  for (const [method, prefix, rule] of prefixes) {
    try { routes.on(method, prefix, rule) }
    catch (error) {
      if (!(error instanceof Error) || !error.message.includes("already declared for route")) throw error
    }
  }
  for (const key of Object.keys(overrides)) if (!registered.has(key) && profile.http) throw new Error("unknown HTTP route limit")
  const owners = new SessionOwners()
  const bodyCounters = new WeakMap<object, { bytes: number }>()
  const excluded = FindMyWay.make<boolean>()
  for (const prefix of ["/healthz", "/readyz", "/openapi.json", "/docs", "/mcp", "/.well-known/oauth-protected-resource"] as const) {
    excluded.on("GET", prefix, true)
    excluded.on("GET", `${prefix}/*`, true)
  }
  const isExcluded = (url: string) => excluded.find("GET", url) !== undefined
  const opaque = custom.some(entry => entry.layer !== undefined)
  const routeFor = (method: string, url: string) => routes.find(method === "HEAD" ? "GET" : method, url)?.handler
  return HttpRouter.middleware<{ provides: Access.Current }>()(effect => {
  const core = Effect.gen(function* () {
    const request = yield* HttpServerRequest.HttpServerRequest
    if (resource && request.url.split("?", 1)[0] === metadataPath) return discovery(resource, request.method)
    // These reserved routes never consume Access.Current; no synthetic principal is installed.
    if (request.method === "GET" && (request.url.split("?", 1)[0] === "/healthz" || request.url.split("?", 1)[0] === "/readyz")) return yield* (effect as Effect.Effect<HttpServerResponse.HttpServerResponse, unknown, never>)
    const route = routeFor(request.method, request.url)
    const isMcp = profile.mcp && mcpRoute.find(request.method, request.url) !== undefined
    const bodyBytes = !isMcp && route ? route.bodyBytes : state.bodyBytes
    const bodyCounter = request.source && typeof request.source === "object" ? bodyCounters.get(request.source) : undefined
    const requestTimeoutMs = !isMcp && route ? route.requestTimeoutMs : state.requestTimeoutMs
    if (state.draining) return HttpServerResponse.jsonUnsafe({ code: "groot.shutting_down", message: "Service is draining" }, { status: 503 })
    if (state.inflight >= state.concurrent) return HttpServerResponse.jsonUnsafe({ code: "groot.busy", message: "Too many requests" }, { status: 429 })
    state.inflight++
    const admitted = Effect.gen(function* () {
    const headers = request.headers, peer = Option.getOrUndefined(request.peerAddress) ?? ""
    const proxied = Object.keys(headers).some(key => key === "forwarded" || key === "via" || key === "x-real-ip" || key.startsWith("x-forwarded-"))
    const length = Number(headers["content-length"] ?? 0)
    if (Number.isFinite(length) && length > bodyBytes) return HttpServerResponse.jsonUnsafe({ code: "groot.invalid_request", message: "Request body too large" }, { status: 413 })
    if (!policy) {
      const origin = headers.origin
      const trustedOrigin = !!origin && !!cors && !isMcp && !isExcluded(request.url) && !!route && cors.origins.has(origin) && cors.methods.has(request.method)
      let validOrigin = trustedOrigin || headers["sec-fetch-site"] !== "cross-site"
      if (origin && !trustedOrigin) { try { const parsed = new URL(origin); validOrigin &&= ["http:", "https:"].includes(parsed.protocol) && parsed.host.toLowerCase() === (headers.host ?? "").toLowerCase() } catch { validOrigin = false } }
      if (!localHost(peer) || !localHost(headers.host ?? "") || proxied || !validOrigin) return HttpServerResponse.jsonUnsafe({ code: "groot.unauthenticated", message: "Authentication required" }, { status: 401 })
    }
    // Use the same URL normalization as Effect's router for both checks.
    let principal: Access.Principal | undefined = policy ? undefined : { subject: "local", workspace: "" }
    let cookieHandle = ""
    let owner: string | undefined
    const session = headers["mcp-session-id"]
    if (policy) {
      const fields = request.source instanceof IncomingMessage ? request.source.headersDistinct : undefined
      const workspace = headers["x-groot-workspace"]
      const oauth = isMcp ? resource : undefined
      const invalid = () => accessFailure({ allowed: false, status: 401, code: "groot.unauthenticated", message: "Authentication required" }, oauth)
      const denied = () => accessFailure({ allowed: false, status: 403, code: "groot.forbidden", message: "Access denied" })
      if ((fields?.["x-groot-workspace"]?.length ?? 0) > 1 || workspace === "" || workspace?.includes(",")) return denied()
      if ((fields?.authorization?.length ?? 0) > 1) return invalid()
      if ((fields?.origin?.length ?? 0) > 1 || oauth && headers.origin !== undefined && headers.origin !== new URL(oauth.resource).origin) return denied()
      if (!isMcp && sessionCookie) {
        const cookie = cookieCredential(sessionCookie, request.method, headers)
        if (cookie === 401) return invalid()
        if (cookie === 403) return denied()
        cookieHandle = cookie
      }
      const guest = isMcp ? publicTools && headers.authorization === undefined :
        route?.guest === true
      if (!guest) {
        const credentials = credentialsFromHeaders(headers, isMcp ? "mcp" : "http", peer, proxied)
        const decision = yield* Access.check(policy, cookieHandle ? { ...credentials, bearer: cookieHandle } : credentials, [])
        if (!decision.allowed) return accessFailure(decision, oauth)
        principal = decision.principal
        if (isMcp) owner = sessionOwner(principal, Access.bindsSessionCredential(policy) ? credentials.bearer : undefined)
      }
      if (isMcp) {
        owner ??= "anonymous"
        if (session !== undefined && !owners.accepts(session, owner)) {
          return HttpServerResponse.jsonUnsafe({
            jsonrpc: "2.0", id: null, error: { code: -32600, message: "Unknown or expired MCP session" },
          }, { status: 404 })
        }
      }
    }
    // Validate cached bodies too: trusted middleware may have read them already.
    if (middlewares.length > 0 && isMcp && request.method === "POST") {
      const checked = yield* Effect.match(Effect.provideService(request.arrayBuffer, HttpIncomingMessage.MaxBodySize, ByteSize.bytes(bodyBytes)), {
        onFailure: error => ({ ok: false as const, tooLarge: error.reason._tag === "RequestParseError" && error.reason.reason === "BodyTooLarge" }),
        onSuccess: bytes => ({ ok: true as const, bytes }),
      })
      if (!checked.ok || checked.bytes.byteLength + (bodyCounter?.bytes ?? 0) > bodyBytes) {
        const tooLarge = checked.ok || checked.tooLarge
        return HttpServerResponse.jsonUnsafe({ code: "groot.invalid_request", message: tooLarge ? "Request body too large" : "Invalid request" }, { status: tooLarge ? 413 : 400 })
      }
    }
    // OAuth clients need HTTP challenges before the SDK decodes tool arguments.
    // The actual tool middleware still enforces every operation.
    let buffered: string | undefined
    if (resource && policy && isMcp && request.method === "POST") {
      const body = yield* Effect.match(Effect.provideService(request.text, HttpIncomingMessage.MaxBodySize, ByteSize.bytes(state.bodyBytes)), {
        onFailure: error => error.reason._tag === "RequestParseError" && error.reason.reason === "BodyTooLarge" ? 413 as const : 400 as const,
        onSuccess: value => value,
      })
      if (typeof body !== "string") return HttpServerResponse.jsonUnsafe({code:"groot.invalid_request",message:body===413?"Request body too large":"Invalid request"}, {status:body})
      buffered = body
      let rpc: { method?: string; params?: { name?: string } } | undefined
      try { rpc = JSON.parse(body) } catch { /* The SDK rejects malformed frames. */ }
      if (rpc?.method === "tools/call") {
        const name = rpc.params?.name
        const required = name ? tools.get(name) : undefined
        if (!principal && (!required || !Access.isPublic(policy, required)))
          return accessFailure({ allowed:false, status:401, code:"groot.unauthenticated", message:"Authentication required" }, resource)
        if (principal && name && required && !Access.isPublic(policy, required)) {
          const decision = yield* Access.authorize(policy, principal, required)
          if (!decision.allowed) return accessFailure(decision, resource)
          approvedOAuthCalls.set(principal, name)
        }
      }
    }
    let webRequest: HttpServerRequest.HttpServerRequest | undefined
    if ((middlewares.length > 0 || Object.keys(overrides).length > 0) && !isMcp && (route || opaque) && ["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"].includes(request.method)) {
      const read = yield* Effect.match(Effect.provideService(request.arrayBuffer, HttpIncomingMessage.MaxBodySize, ByteSize.bytes(bodyBytes)), {
        onFailure: error => ({ ok: false as const, tooLarge: error.reason._tag === "RequestParseError" && error.reason.reason === "BodyTooLarge" }),
        onSuccess: bytes => ({ ok: true as const, bytes }),
      })
      if (!read.ok || read.bytes.byteLength + (bodyCounter?.bytes ?? 0) > bodyBytes) {
        const tooLarge = read.ok || read.tooLarge
        const fault = { code: "groot.invalid_request", message: tooLarge ? "Request body too large" : "Invalid request", status: tooLarge ? 413 : 400, outcome: "rejected" as const }
        const response = HttpServerResponse.jsonUnsafe({ code: fault.code, message: fault.message }, { status: fault.status })
        return route?.operation ? yield* observe(route.operation, "http", Effect.succeed(response), () => fault, () => fault) : response
      }
      const bodyProperties = new Set(["arrayBuffer", "text", "json", "urlParamsBody", "stream", "multipart", "multipartStream"])
      const replay = (original: HttpServerRequest.HttpServerRequest): HttpServerRequest.HttpServerRequest => {
        const type = original.headers["content-type"]
        const bufferedBody = HttpServerRequest.fromWeb(new Request("http://localhost/", { method: "POST", headers: type ? { "content-type": type } : {}, body: read.bytes }))
        return new Proxy(original, { get(target, property) {
          if (property === "modify") return (options: Parameters<typeof target.modify>[0]) => replay(target.modify(options))
          return typeof property === "string" && bodyProperties.has(property) ? Reflect.get(bufferedBody, property, bufferedBody) : Reflect.get(target, property, target)
        } })
      }
      webRequest = replay(request)
    }
    const handler = webRequest ? Effect.provideService(effect, HttpServerRequest.HttpServerRequest, webRequest) : (guard || buffered !== undefined) && request.method === "POST" && isMcp
      ? Effect.provideService(effect, HttpServerRequest.HttpServerRequest, new Proxy(request, {
        get(target, property) {
          if (property !== "text") return Reflect.get(target, property, target)
          const text = buffered === undefined ? target.text : Effect.succeed(buffered)
          return guard ? Effect.map(text, guard) : text
        }
      }))
      : effect
    // An anonymous operation never receives a synthetic Access.Current.
    const scoped = principal ? Effect.provideService(handler, Access.Current, principal) :
      handler as Effect.Effect<HttpServerResponse.HttpServerResponse, unknown, never>
    const response = yield* (sessionCookie && !isMcp
      ? Effect.provideService(scoped, BrowserSession, { cookie: sessionCookie, handle: cookieHandle }) : scoped)
      .pipe(Effect.provideService(HttpIncomingMessage.MaxBodySize, ByteSize.bytes(bodyBytes)))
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
    const timed = Effect.timeoutOrElse(Effect.raceFirst(Effect.interruptible(admitted), draining), { duration: requestTimeoutMs, orElse: () => Effect.succeed(HttpServerResponse.jsonUnsafe({ code: "groot.timeout", message: "Request timed out" }, { status: 504 })) })
    return yield* Effect.ensuring(timed, Effect.sync(() => { state.inflight-- }))
  })
  const wrapped = middlewares.reduceRight((next, middleware) => middleware(next) as typeof core, core)
  const bounded = middlewares.length === 0 ? core : Effect.gen(function* () {
    const request = yield* HttpServerRequest.HttpServerRequest
    const route = routeFor(request.method, request.url)
    const isMcp = profile.mcp && mcpRoute.find(request.method, request.url) !== undefined
    const bodyBytes = !isMcp && route ? route.bodyBytes : state.bodyBytes
    const requestTimeoutMs = !isMcp && route ? route.requestTimeoutMs : state.requestTimeoutMs
    const counter = { bytes: 0 }
    if (request.source && typeof request.source === "object") bodyCounters.set(request.source, counter)
    // Middleware is trusted application code, but ordinary body APIs still
    // inherit the effective route bound before middleware can populate caches.
    const limitRequest = (original: HttpServerRequest.HttpServerRequest): HttpServerRequest.HttpServerRequest => new Proxy(original, { get(target, property) {
      if (property === "modify") return (options: Parameters<typeof target.modify>[0]) => limitRequest(target.modify(options))
      if (property === "stream") {
        return Stream.mapEffect(target.stream, bytes => {
          counter.bytes += bytes.byteLength
          return counter.bytes > bodyBytes ? Effect.fail(new HttpServerError.HttpServerError({ reason: new HttpServerError.RequestParseError({ request: target, reason: "BodyTooLarge" }) })) : Effect.succeed(bytes)
        })
      }
      return Reflect.get(target, property, target)
    } })
    const protectedEffect = Effect.provideService(Effect.provideService(wrapped, HttpServerRequest.HttpServerRequest, limitRequest(request)), HttpIncomingMessage.MaxBodySize, ByteSize.bytes(bodyBytes))
    const timed = Effect.timeoutOrElse(Effect.interruptible(protectedEffect), {
      duration: requestTimeoutMs,
      orElse: () => Effect.succeed(HttpServerResponse.jsonUnsafe({ code: "groot.timeout", message: "Request timed out" }, { status: 504 })),
    })
    return yield* Effect.catch(timed, error => {
      if (!HttpServerError.isHttpServerError(error) || error.reason._tag !== "RequestParseError" || error.reason.reason !== "BodyTooLarge") return Effect.fail(error)
      return Effect.succeed(HttpServerResponse.jsonUnsafe({ code: "groot.invalid_request", message: "Request body too large" }, { status: 413 }))
    })
  })
  if (!cors) return bounded
  return Effect.gen(function* () {
    const request = yield* HttpServerRequest.HttpServerRequest
    if (isExcluded(request.url)) return yield* bounded
    const origin = request.headers.origin
    let sameOrigin = false
    if (origin) { try { const url = new URL(origin); sameOrigin = url.origin === origin && url.host.toLowerCase() === (request.headers.host ?? "").toLowerCase() && url.protocol === (request.protocol ?? "http") + ":" } catch { /* deny malformed origins */ } }
    const rawMethod = request.headers["access-control-request-method"]
    const rawHeaders = request.headers["access-control-request-headers"]
    const preflight = request.method === "OPTIONS" && (rawMethod !== undefined || rawHeaders !== undefined || origin !== undefined && !sameOrigin)
    const known = preflight ? ["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"].some(method => !!routeFor(method, request.url)) : !!routeFor(request.method, request.url)
    const fields = request.source instanceof IncomingMessage ? request.source.headersDistinct : undefined
    const vary = (response: HttpServerResponse.HttpServerResponse) => preflight
      ? withVary(response, "Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers") : withVary(response, "Origin")
    const forbidden = () => vary(HttpServerResponse.jsonUnsafe({ code: "groot.forbidden", message: "Access denied" }, { status: 403 }))
    if ((fields?.origin?.length ?? 0) > 1 || preflight && (fields?.["access-control-request-method"]?.length ?? 0) > 1) return forbidden()
    if (preflight) {
      const peer = Option.getOrUndefined(request.peerAddress) ?? ""
      const proxied = Object.keys(request.headers).some(key => key === "forwarded" || key === "via" || key === "x-real-ip" || key.startsWith("x-forwarded-"))
      if (!policy && (!localHost(peer) || !localHost(request.headers.host ?? "") || proxied)) return forbidden()
      const requestedHeaders = rawHeaders === undefined ? [] : rawHeaders.split(",").map(value => value.trim().toLowerCase())
      if (!origin || !cors.origins.has(origin) || !known || !rawMethod || !cors.methods.has(rawMethod) || !routeFor(rawMethod, request.url) || requestedHeaders.some(value => !value || !cors.headers.has(value))) return forbidden()
      return corsHeaders(vary(HttpServerResponse.empty({ status: 204 })), cors, origin, true, rawMethod, requestedHeaders)
    }
    if (!known) {
      if (opaque && origin && !sameOrigin) return forbidden()
      return yield* bounded
    }
    if (origin && !sameOrigin && (!cors.origins.has(origin) || !cors.methods.has(request.method))) return forbidden()
    const decorate = (response: HttpServerResponse.HttpServerResponse) => {
      const varied = vary(response)
      return origin && cors.origins.has(origin) && cors.methods.has(request.method) ? corsHeaders(varied, cors, origin, false) : varied
    }
    const response = yield* bounded
    // Applications may set Vary in a pre-response hook. Restore the CORS
    // headers after those hooks have run, not only on the immediate response.
    yield* HttpEffect.appendPreResponseHandler((_, final) => Effect.succeed(decorate(final)))
    return decorate(response)
  })
  }, { global: true })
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
export function run(
  operations: readonly Operation[] | Effect.Effect<readonly Operation[] | Startup, unknown, Scope.Scope>,
  options: {
    readonly name?: string
    readonly telemetry?: Layer.Layer<any, never, never>
    readonly access?: Access.Policy | Access.ScopedPolicy | undefined
    readonly limits?: Access.Limits | undefined
    readonly readiness?: readonly Access.ReadyCheck[] | undefined
    readonly custom?: readonly CustomTransport[] | undefined
    readonly httpMiddleware?: readonly HttpMiddleware[] | undefined
    readonly cors?: HttpCors | undefined
  } = {},
): void {
  const program = Effect.scoped(Effect.gen(function* () {
    const stdio = stdioEnabled()
    const address = listenAddress(stdio ? "127.0.0.1:0" : process.env.GROOT_ADDR || "127.0.0.1:8080")
    const limit = (value: number | undefined, fallback: number) => { const result = value ?? fallback; if (!Number.isSafeInteger(result) || result <= 0) throw new Error("invalid runtime limit"); return result }
    const shutdown = Deferred.makeUnsafe<void>()
    const state: RuntimeState = { shutdown, inflight: 0, draining: false, bodyBytes: limit(options.limits?.bodyBytes, 1048576), concurrent: limit(options.limits?.concurrent, 128), requestTimeoutMs: limit(options.limits?.requestTimeoutMs, 30000), drainTimeoutMs: limit(options.limits?.drainTimeoutMs, 10000) }
    const readyTimeoutMs = limit(options.limits?.readyTimeoutMs, 1000)
    const cors = corsSnapshot(options.cors, process.env.GROOT_ENV === "production")
    const routeLimits = routeLimitsSnapshot(options.limits?.httpRoutes)
    if (options.httpMiddleware !== undefined && (!Array.isArray(options.httpMiddleware) || options.httpMiddleware.some(middleware => typeof middleware !== "function"))) throw new Error("invalid HTTP middleware")
    const middlewares = Object.freeze([...(options.httpMiddleware ?? [])])
    if (!stdio && !options.access && (!address.host || !localHost(address.host))) return yield* Effect.fail(new Error("non-loopback listener requires an access policy"))
    const reserved = (route: string) => ["/healthz", "/readyz", "/openapi.json", "/docs", "/mcp", "/.well-known/oauth-protected-resource"].some(path => route === path || route.startsWith(path + "/"))
    if (options.custom?.some(entry => entry.routes?.some(route => reserved(route.path)))) return yield* Effect.fail(new Error("reserved management path"))
    if (options.access && options.custom?.some(entry => entry.layer)) return yield* Effect.fail(new Error("custom transports require an integrated access policy"))
    const policy = yield* Access.acquire(options.access)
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
    const publicTools = enabledTools.some(operation => Access.isPublic(policy, requiredOperations(operation)))
    const guard = mcpIntegerGuard(new Map(enabledTools.map(operation =>
      [operation.contract?.toolName ?? operationName(operation), operation.contract?.input ?? Input])))
    if (stdio) {
      if (!profile.mcp) return yield* Effect.fail(new Error("MCP transport is disabled"))
      const stdioAuth = new WeakMap<object, Effect.Effect<Access.Decision>>()
      const registrations = Layer.mergeAll(Layer.empty, ...enabledTools.map(operation => mcpTool(operation, policy, publicTools, "mcp-stdio", stdioAuth)))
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
    const ready = HttpRouter.add("GET", "/readyz", Effect.gen(function* () {
      if (state.draining) return notReady
      const checks = Effect.as(Effect.all(options.readiness ?? []), HttpServerResponse.jsonUnsafe({ status: "ready" })).pipe(Effect.catch(() => Effect.succeed(notReady)))
      const response = yield* Effect.timeoutOrElse(checks, { duration: readyTimeoutMs, orElse: () => Effect.succeed(notReady) })
      if (response.status !== 200 || !cors) return response
      const probe = process.env.GROOT_DEV_CORS_PROBE
      if (!probe) return response
      const request = yield* HttpServerRequest.HttpServerRequest
      const fields = request.source instanceof IncomingMessage ? request.source.headersDistinct : undefined
      if ((fields?.["x-groot-dev-probe"]?.length ?? 0) > 1 || request.headers["x-groot-dev-probe"] !== probe) return response
      return HttpServerResponse.setHeader(response, "x-groot-dev-origins", [...cors.origins].join(","))
    }))
    const tools = enabledTools.map(operation => mcpTool(operation, policy, publicTools))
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
        const guest = Access.isPublic(policy, [route.operation, ...(route.dependencies ?? [])])
        if (policy && !guest) {
          const current = yield* Effect.serviceOption(Access.Current)
          if (Option.isNone(current)) return accessFailure({ allowed: false, status: 401, code: "groot.unauthenticated", message: "Authentication required" })
          const decision = yield* Access.authorize(policy, current.value, [route.operation, ...(route.dependencies ?? [])])
          if (!decision.allowed) return accessFailure(decision)
        }
        const handle = guest ? Effect.updateContext(route.handler, (ctx: Context.Context<never>) => Context.omit(Access.Current)(ctx)) : route.handler
        return yield* Effect.catchCause(handle, () => Effect.succeed(HttpServerResponse.jsonUnsafe({ code: "groot.internal", message: "Internal error" }, { status: 500 })))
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
      Layer.mergeAll(health, ready, admission(policy, state, profile, publicTools, options.custom ?? [], guard, cors, middlewares, routeLimits), profile.http ? httpRoutes(entries, policy, options.name) : Layer.empty, profile.mcp ? mcp : Layer.empty, ...customLayers),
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

export const supportsAccessContracts = true

/** Export contracts from the same native Effect schemas used by the live host. */
export function exportContracts(operations: readonly Operation[], protectedAccess = false, name = "Groot", accessOptions: AccessContractOptions = {}) {
  validateRegistrations(operations)
  const schema = (value: Schema.Constraint, strict = false) => {
    const document = Schema.toJsonSchemaDocument(value, { onExcessProperty: strict ? "error" : "ignore" })
    return Object.keys(document.definitions).length ? { ...document.schema, $defs: document.definitions } : document.schema
  }
  return {
    openapi: (() => {
      const api = businessAPI(protectedAccess, name, accessOptions)
      const [first, ...rest] = operations.filter(operation => operation.http)
      return first ? OpenApi.fromApi(api.add(httpGroup(first, protectedAccess, accessOptions), ...rest.map(operation => httpGroup(operation, protectedAccess, accessOptions)))) : OpenApi.fromApi(api)
    })(),
    tools: { tools: operations.filter(operation => operation.mcp).map(operation => {
      const meta = toolContractMeta(publicErrors(operation.faults ?? [], operation.declaredErrors ?? []), protectedAccess, `operation:${operation.feature}/${operation.name}`, accessOptions, operation.dependencies)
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
