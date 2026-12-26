import { createServer } from "node:http"
import { NodeHttpServer, NodeRuntime } from "@effect/platform-node"
import { Cause, Effect, Exit, Layer, Runtime, Schema } from "effect"
import type { Scope } from "effect"
import { McpProtocol, McpServer, Tool, Toolkit } from "effect/ai"
import { HttpRouter, HttpServerResponse } from "effect/http"
import { HttpApi, HttpApiBuilder, HttpApiEndpoint, HttpApiError, HttpApiGroup, OpenApi } from "effect/http-api"

export interface Operation {
  readonly feature: string
  readonly name: string
  readonly execute: (value: string) => Effect.Effect<string, unknown>
  readonly http: boolean
  readonly mcp: boolean
}

const Input = Schema.Struct({ value: Schema.String })
const Output = Schema.Struct({ result: Schema.String })

function operationName({ feature, name }: Operation): string {
  return `${feature}_${name}`.replaceAll("-", "_")
}

function execute<E>(operation: Operation, value: string, failure: E) {
  return Effect.suspend(() => operation.execute(value)).pipe(
    Effect.map((result) => ({ result })),
    Effect.catchCause((cause) =>
      Cause.hasInterruptsOnly(cause) ? Effect.interrupt : Effect.fail(failure))
  )
}

function httpGroup(operation: Operation) {
  const id = operationName(operation)
  return HttpApiGroup.make(id).add(HttpApiEndpoint.post("execute", `/v1/${operation.feature}/${operation.name}`, {
    payload: Input,
    success: Output,
    error: HttpApiError.InternalServerErrorNoContent
  }).annotate(OpenApi.Identifier, id))
}

function httpRoutes(operations: readonly Operation[]) {
  const exposed = operations.filter((operation) => operation.http)
  const api = HttpApi.make("Groot")
    .annotate(OpenApi.Title, "Groot")
    .annotate(OpenApi.Version, "1.0.0")
  const options = process.env.GROOT_ENV === "production" ? {} : { openapiPath: "/openapi.json" as const }
  const [first, ...rest] = exposed
  if (!first) return HttpApiBuilder.layer(api, options)

  const exposedApi = api.add(httpGroup(first), ...rest.map(httpGroup))
  const handle = (operation: Operation) =>
    HttpApiBuilder.group(exposedApi, operationName(operation), (handlers) =>
      handlers.handle("execute", ({ payload }) =>
        execute(operation, payload.value, new HttpApiError.InternalServerError({}))))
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
    failure: Schema.Literal("Internal error")
  }))
  return McpServer.toolkit(toolkit).pipe(
    Layer.provide(toolkit.toLayer({
      [name]: ({ value }) => execute(operation, value, "Internal error" as const)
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
