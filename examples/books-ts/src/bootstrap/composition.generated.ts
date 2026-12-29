import { Application } from "./application.js"
import * as Effect from "effect/Effect"
import * as Layer from "effect/Layer"
import * as Context from "effect/Context"
import { Config, Fault, Groot, run, startupOptions } from "@groot/typescript-runtime"
import { Schema, Settings } from "../settings.js"
import { PlanLister as Port0_0 } from "../modules/invoices/ports/inbound/plan-lister.js"
import { Plans as Port1_0 } from "../modules/invoices/ports/inbound/plans.js"
import { Preview as Port2_0 } from "../modules/invoices/ports/inbound/preview.js"
import { Preview as Port3_0 } from "../modules/invoices/ports/inbound/preview.js"
import { Preview as Port4_0 } from "../modules/invoices/ports/inbound/preview.js"
import { PlanSplitter as Port4_1 } from "../modules/invoices/ports/inbound/plan-splitter.js"
import { handle as Handler0, declaredErrors as Declared0 } from "../modules/invoices/adapters/inbound/http/list-plans.js"
import { preview as Handler3, previewErrors as Declared3 } from "../modules/invoices/adapters/inbound/http/invoices.controller.js"
import { previewPlan as Handler4, previewPlanErrors as Declared4 } from "../modules/invoices/adapters/inbound/mcp/payments.controller.js"
import { Input as Input0, Output as Output0, Metadata as Metadata0 } from "../modules/invoices/adapters/inbound/http/list-plans.js"
import { Input as Input3, Output as Output3, Metadata as Metadata3 } from "../modules/invoices/adapters/inbound/http/preview.js"
import { Input as Input4, Output as Output4, Metadata as Metadata4 } from "../modules/invoices/adapters/inbound/mcp/preview-plan.js"
import { Errors as ErrorsInvoices } from "../modules/invoices/errors.js"
import { PlanLister as Dependency0 } from "../modules/invoices/ports/inbound/plan-lister.js"
import { PlanStore as Dependency1 } from "../modules/invoices/ports/outbound/plan-store.js"

import { Module as Module0 } from "../modules/invoices/module.js"
run(Effect.gen(function* () {
  const options = yield* Effect.sync(() => startupOptions())
  if (options.http && !Application.transports.http) throw new Error("deployment enables http but the application does not declare that host")
  if (options.mcp && !Application.transports.mcp) throw new Error("deployment enables mcp but the application does not declare that host")
  const store = yield* Config.make(Schema, { directory: options.configDirectory, strict: true })
  yield* Config.watch(store, 1000)
  const ResolvedMetadata0 = true && options.http ? yield* Config.resolveTransportMetadata(store.service, Metadata0) : {}
  const ResolvedMetadata3 = true && options.http ? yield* Config.resolveTransportMetadata(store.service, Metadata3) : {}
  const ResolvedMetadata4 = true && options.mcp ? yield* Config.resolveTransportMetadata(store.service, Metadata4) : {}
  const transportKeys = new Set<string>()
  const registerTransport = (transport: string, method: string, name: string) => { const key = JSON.stringify([transport, method, name]); if (transportKeys.has(key)) throw new Error("duplicate transport registration"); transportKeys.add(key) }
  if (true && options.http) registerTransport("http", (ResolvedMetadata0 as {method?: string}).method ?? "POST", (ResolvedMetadata0 as {path?: string}).path ?? "/v1/invoices/list-plans")
  if (false && options.mcp) registerTransport("mcp", "", (ResolvedMetadata0 as {toolName?: string}).toolName ?? "invoices_list_plans")
  if (false && options.http) registerTransport("http", ({} as {method?: string}).method ?? "POST", ({} as {path?: string}).path ?? "/v1/invoices/plans")
  if (false && options.mcp) registerTransport("mcp", "", ({} as {toolName?: string}).toolName ?? "invoices_plans")
  if (false && options.http) registerTransport("http", ({} as {method?: string}).method ?? "POST", ({} as {path?: string}).path ?? "/v1/invoices/preview")
  if (false && options.mcp) registerTransport("mcp", "", ({} as {toolName?: string}).toolName ?? "invoices_preview")
  if (true && options.http) registerTransport("http", (ResolvedMetadata3 as {method?: string}).method ?? "POST", (ResolvedMetadata3 as {path?: string}).path ?? "/v1/invoices/preview")
  if (false && options.mcp) registerTransport("mcp", "", (ResolvedMetadata3 as {toolName?: string}).toolName ?? "invoices_preview")
  if (false && options.http) registerTransport("http", (ResolvedMetadata4 as {method?: string}).method ?? "POST", (ResolvedMetadata4 as {path?: string}).path ?? "/v1/invoices/preview-plan")
  if (true && options.mcp) registerTransport("mcp", "", (ResolvedMetadata4 as {toolName?: string}).toolName ?? "invoices_preview_plan")
  Fault.declare(ErrorsInvoices, (Metadata0 as { declaredErrors?: readonly string[] }).declaredErrors ?? Declared0)
  Fault.declare(ErrorsInvoices, (Metadata3 as { declaredErrors?: readonly string[] }).declaredErrors ?? Declared3)
  Fault.declare(ErrorsInvoices, (Metadata4 as { declaredErrors?: readonly string[] }).declaredErrors ?? Declared4)

  const graph = Groot.reachable(Application.modules, [...(true && options.http || false && options.mcp ? [Port0_0] : []), ...(false && options.http || false && options.mcp ? [Port1_0] : []), ...(false && options.http || false && options.mcp ? [Port2_0] : []), ...(true && options.http || false && options.mcp ? [Port3_0] : []), ...(false && options.http || true && options.mcp ? [Port4_0, Port4_1] : [])], [{ provider: Dependency0, requires: [Dependency1] }])
  const context = yield* Layer.build(Layer.provide(graph, Layer.mergeAll(Layer.succeed(Settings, store.service))))
  return { operations: [
  { feature: "invoices", name: "list-plans", http: true && options.http, mcp: false && options.mcp, contract: { input: Input0, output: Output0, ...ResolvedMetadata0 }, dependencies: ["operation:invoices/plan-lister"], faults: ErrorsInvoices, declaredErrors: (Metadata0 as { declaredErrors?: readonly string[] }).declaredErrors ?? Declared0, execute: (value: Parameters<typeof Handler0>[1]) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.gen(function* () { const service0 = yield* Port0_0; return yield* Handler0(service0, value) }), Context.add(context, Settings, pinned))) },
  { feature: "invoices", name: "plans", http: false && options.http, mcp: false && options.mcp, execute: (value: string) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.as(Port1_0, ""), Context.add(context, Settings, pinned))) },
  { feature: "invoices", name: "preview", http: false && options.http, mcp: false && options.mcp, execute: (value: string) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.as(Port2_0, ""), Context.add(context, Settings, pinned))) },
  { feature: "invoices", name: "preview", http: true && options.http, mcp: false && options.mcp, contract: { input: Input3, output: Output3, ...ResolvedMetadata3 }, dependencies: ["operation:invoices/preview"], faults: ErrorsInvoices, declaredErrors: (Metadata3 as { declaredErrors?: readonly string[] }).declaredErrors ?? Declared3, execute: (value: Parameters<typeof Handler3>[1]) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.gen(function* () { const service0 = yield* Port3_0; return yield* Handler3(service0, value) }), Context.add(context, Settings, pinned))) },
  { feature: "invoices", name: "preview-plan", http: false && options.http, mcp: true && options.mcp, contract: { input: Input4, output: Output4, ...ResolvedMetadata4 }, dependencies: ["operation:invoices/preview","operation:invoices/plan-splitter"], faults: ErrorsInvoices, declaredErrors: (Metadata4 as { declaredErrors?: readonly string[] }).declaredErrors ?? Declared4, execute: (value: Parameters<typeof Handler4>[2]) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.gen(function* () { const service0 = yield* Port4_0; const service1 = yield* Port4_1; return yield* Handler4(service0, service1, value) }), Context.add(context, Settings, pinned))) }
  ], http: options.http, mcp: options.mcp }
}), { ...{ name: Application.name }, access: Application.access, limits: Application.limits, readiness: Application.readiness, telemetry: Application.telemetry, custom: Application.transports.custom })
