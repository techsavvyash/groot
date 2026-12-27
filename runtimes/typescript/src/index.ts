import * as Effect from "effect/Effect"

/** Report process liveness independently of any transport or storage provider. */
export const health = Effect.sync(() => ({ status: "ok" } as const))

export * from "./providers.ts"
export * as Groot from "./providers.ts"
export { run, exportContracts, supportsAccessContracts, operation, type Operation, type Contract } from "./host.ts"

export * as Config from "./config.ts"

export { startupOptions, type StartupOptions } from "./project.ts"

export * as Fault from "./fault.ts"

export { Http, Mcp, Custom, type CustomTransport } from "./transports.ts"

export { materializeSchema, supportsFiniteSchemas, type SchemaNode } from "./schema.ts"

export * as Access from "./access.ts"
export type { Limits, RequestLimits } from "./access.ts"

export { Telemetry } from "./telemetry.ts"

export type { HttpCors } from "./http-options.ts"
