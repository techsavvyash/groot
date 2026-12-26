import { createServer } from "node:http"
import { NodeHttpServer, NodeRuntime } from "@effect/platform-node"
import { Cause, Effect, Exit, Layer, Result, Runtime, Schema } from "effect"
import * as Fault from "./fault.ts"
import type { Scope } from "effect"
import { McpProtocol, McpServer, Tool, Toolkit } from "effect/ai"
import { HttpRouter, HttpServerResponse } from "effect/http"
import { HttpApi, HttpApiBuilder, HttpApiEndpoint, HttpApiError, HttpApiGroup, HttpApiSchema, OpenApi } from "effect/http-api"

export interface Operation {
  readonly feature: string
  readonly name: string
  readonly execute: (value: string) => Effect.Effect<string, unknown>
  readonly http: boolean
  readonly mcp: boolean
  readonly faults?: readonly Fault.Definition[]
  readonly declaredErrors?: readonly string[]
}

const Input = Schema.Struct({ value: Schema.String })
const Output = Schema.Struct({ result: Schema.String })
class PublicInvalid extends Schema.TaggedError<PublicInvalid>()("PublicInvalid", { code: Schema.String, message: Schema.String }, { httpApiStatus: 400 }) {}
class PublicUnavailable extends Schema.TaggedError<PublicUnavailable>()("PublicUnavailable", { code: Schema.String, message: Schema.String }, { httpApiStatus: 503 }) {}
const PublicFailure = Schema.Union([Schema.Literal("Internal error"), Schema.Struct({ code: Schema.String, message: Schema.String })])

function operationName({ feature, name }: Operation): string {
  return `${feature}_${name}`.replaceAll("-", "_")
}

function execute<E>(operation: Operation, value: string, failure: (fault: Fault.PublicFault) => E) {
  return Effect.suspend(() => operation.execute(value)).pipe(
    Effect.map((result) => ({ result })),
    Effect.catchCause((cause) => {
      if (Cause.hasInterruptsOnly(cause)) return Effect.interrupt
      const result = Cause.findFail(cause)
      const fault = Fault.classify(Result.isSuccess(result) ? result.success.error : undefined, operation.faults ?? [], operation.declaredErrors ?? [])
      return Effect.fail(failure(fault))
    })
  )
}

function httpGroup(operation: Operation) {
  const id = operationName(operation)
  return HttpApiGroup.make(id).add(HttpApiEndpoint.post("execute", `/v1/${operation.feature}/${operation.name}`, {
    payload: Input,
    success: Output,
    error: [PublicInvalid.pipe(HttpApiSchema.status(400)), PublicUnavailable.pipe(HttpApiSchema.status(503)), HttpApiError.InternalServerErrorNoContent]
  }).annotate(OpenApi.Identifier, id))
}

function httpRoutes(operations: readonly Operation[]) {
  const exposed = operations.filter((operation) => operation.http)
  const api = HttpApi.make("Groot").annotate(OpenApi.Title, "Groot").annotate(OpenApi.Version, "1.0.0")
  const options = process.env.GROOT_ENV === "production" ? {} : { openapiPath: "/openapi.json" as const }
  const [first, ...rest] = exposed
  if (!first) return HttpApiBuilder.layer(api, options)

  const exposedApi = api.add(httpGroup(first), ...rest.map(httpGroup))
  const handle = (operation: Operation) =>
    HttpApiBuilder.group(exposedApi, operationName(operation), (handlers) =>
      handlers.handle("execute", ({ payload }) =>
        execute(operation, payload.value, fault => fault.status === 400 ? new PublicInvalid({ code: fault.code, message: fault.message }) : fault.status === 503 ? new PublicUnavailable({ code: fault.code, message: fault.message }) : new HttpApiError.InternalServerError({}))))
  return HttpApiBuilder.layer(exposedApi, options).pipe(
    Layer.provide([handle(first), ...rest.map(handle)])
  )
}

function mcpTool(operation: Operation) {
  const name = operationName(operation)
  const toolkit = Toolkit.make(Tool.make(name, {
    description: `Run ${operation.feature} ${operation.name}`,
    parameters: Input,
    success: Output,
    failure: PublicFailure
  }))
  return McpServer.toolkit(toolkit).pipe(
    Layer.provide(toolkit.toLayer({
      [name]: ({ value }) => execute(operation, value, fault => fault.status === 500 ? "Internal error" as const : { code: fault.code, message: fault.message })
    }))
  )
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
export function run(operations: readonly Operation[] | Effect.Effect<readonly Operation[] | Startup, unknown, Scope.Scope>): void {
  NodeRuntime.runMain(Effect.scoped(Effect.gen(function* () {
    const address = listenAddress(process.env.GROOT_ADDR || "127.0.0.1:8080")
    const started = Effect.isEffect(operations) ? yield* operations : operations
    const profile: Startup = Array.isArray(started) ? { operations: started, http: true, mcp: true } : started as Startup
    const entries = profile.operations
    for (const operation of entries) Fault.declare(operation.faults ?? [], operation.declaredErrors ?? [])
    const health = HttpRouter.add("GET", "/healthz", HttpServerResponse.jsonUnsafe({ status: "ok" }))
    const tools = entries.filter((operation) => operation.mcp).map(mcpTool)
    const mcp = McpServer.layerHttp({
      name: "Groot",
      version: "1.0.0",
      path: "/mcp",
      protocols: [McpProtocol.v2025_11_25, McpProtocol.v2025_06_18, McpProtocol.v2025_03_26],
      registrations: Layer.mergeAll(Layer.empty, ...tools)
    })
    yield* Layer.launch(HttpRouter.serve(
      Layer.mergeAll(health, profile.http ? httpRoutes(entries) : Layer.empty, profile.mcp ? mcp : Layer.empty),
      { disableLogger: true }
    ).pipe(Layer.provide(NodeHttpServer.layer(createServer, address))))
  })), {
    teardown: (exit, onExit) => {
      if (Exit.isFailure(exit) && Cause.hasInterruptsOnly(exit.cause)) onExit(0)
      else Runtime.defaultTeardown(exit, onExit)
    }
  })
}

/** Export contracts from the same native Effect schemas used by the live host. */
export function exportContracts(operations: readonly Operation[]) {
  const schema = (value: typeof Input | typeof Output) => {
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
      name: operationName(operation), description: `Run ${operation.feature} ${operation.name}`,
      inputSchema: schema(Input), outputSchema: schema(Output),
      annotations: { readOnlyHint: false, destructiveHint: true, idempotentHint: false, openWorldHint: true }
    })) }
  }
}
