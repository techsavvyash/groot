import { Application } from "./application.js"
import * as Effect from "effect/Effect"
import * as Layer from "effect/Layer"
import * as Context from "effect/Context"
import { Config, Fault, Groot, run, startupOptions } from "@groot/typescript-runtime"
import { Schema, Settings } from "../settings.js"
import { PlanLister as InvoicesInbound_PlanLister } from "../modules/invoices/ports/inbound/plan-lister.js"
import { Plans as InvoicesInbound_Plans } from "../modules/invoices/ports/inbound/plans.js"
import { Preview as InvoicesInbound_Preview } from "../modules/invoices/ports/inbound/preview.js"
import { PlanSplitter as InvoicesInbound_PlanSplitter } from "../modules/invoices/ports/inbound/plan-splitter.js"
import { handle as HandlerInvoicesHTTP_ListPlans, declaredErrors as DeclaredInvoicesHTTP_ListPlans } from "../modules/invoices/adapters/inbound/http/list-plans.js"
import { preview as HandlerInvoicesHTTP_Preview, previewErrors as DeclaredInvoicesHTTP_Preview } from "../modules/invoices/adapters/inbound/http/invoices.controller.js"
import { previewPlan as HandlerInvoicesMCP_PreviewPlan, previewPlanErrors as DeclaredInvoicesMCP_PreviewPlan } from "../modules/invoices/adapters/inbound/mcp/payments.controller.js"
import { Input as InputInvoicesHTTP_ListPlans, Output as OutputInvoicesHTTP_ListPlans, Metadata as MetadataInvoicesHTTP_ListPlans } from "../modules/invoices/adapters/inbound/http/list-plans.js"
import { Input as InputInvoicesHTTP_Preview, Output as OutputInvoicesHTTP_Preview, Metadata as MetadataInvoicesHTTP_Preview } from "../modules/invoices/adapters/inbound/http/preview.js"
import { Input as InputInvoicesMCP_PreviewPlan, Output as OutputInvoicesMCP_PreviewPlan, Metadata as MetadataInvoicesMCP_PreviewPlan } from "../modules/invoices/adapters/inbound/mcp/preview-plan.js"
import { Errors as ErrorsInvoices } from "../modules/invoices/errors.js"
import { PlanStore as InvoicesOutbound_PlanStore } from "../modules/invoices/ports/outbound/plan-store.js"

import { Module as InvoicesModule } from "../modules/invoices/module.js"
run(Effect.gen(function* () {
  const options = yield* Effect.sync(() => startupOptions())
  if (options.http && !Application.transports.http) throw new Error("deployment enables http but the application does not declare that host")
  if (options.mcp && !Application.transports.mcp) throw new Error("deployment enables mcp but the application does not declare that host")
  const store = yield* Config.make(Schema, { directory: options.configDirectory, strict: true })
  yield* Config.watch(store, 1000)
  const ResolvedMetadataInvoicesHTTP_ListPlans = true && options.http ? yield* Config.resolveTransportMetadata(store.service, MetadataInvoicesHTTP_ListPlans) : {}
  const ResolvedMetadataInvoicesHTTP_Preview = true && options.http ? yield* Config.resolveTransportMetadata(store.service, MetadataInvoicesHTTP_Preview) : {}
  const ResolvedMetadataInvoicesMCP_PreviewPlan = true && options.mcp ? yield* Config.resolveTransportMetadata(store.service, MetadataInvoicesMCP_PreviewPlan) : {}
  const transportKeys = new Set<string>()
  const registerTransport = (transport: string, method: string, name: string) => { const key = JSON.stringify([transport, method, name]); if (transportKeys.has(key)) throw new Error("duplicate transport registration"); transportKeys.add(key) }
  if (true && options.http) registerTransport("http", (ResolvedMetadataInvoicesHTTP_ListPlans as {method?: string}).method ?? "POST", (ResolvedMetadataInvoicesHTTP_ListPlans as {path?: string}).path ?? "/v1/invoices/list-plans")
  if (false && options.mcp) registerTransport("mcp", "", (ResolvedMetadataInvoicesHTTP_ListPlans as {toolName?: string}).toolName ?? "invoices_list_plans")
  if (false && options.http) registerTransport("http", ({} as {method?: string}).method ?? "POST", ({} as {path?: string}).path ?? "/v1/invoices/plans")
  if (false && options.mcp) registerTransport("mcp", "", ({} as {toolName?: string}).toolName ?? "invoices_plans")
  if (false && options.http) registerTransport("http", ({} as {method?: string}).method ?? "POST", ({} as {path?: string}).path ?? "/v1/invoices/preview")
  if (false && options.mcp) registerTransport("mcp", "", ({} as {toolName?: string}).toolName ?? "invoices_preview")
  if (true && options.http) registerTransport("http", (ResolvedMetadataInvoicesHTTP_Preview as {method?: string}).method ?? "POST", (ResolvedMetadataInvoicesHTTP_Preview as {path?: string}).path ?? "/v1/invoices/preview")
  if (false && options.mcp) registerTransport("mcp", "", (ResolvedMetadataInvoicesHTTP_Preview as {toolName?: string}).toolName ?? "invoices_preview")
  if (false && options.http) registerTransport("http", (ResolvedMetadataInvoicesMCP_PreviewPlan as {method?: string}).method ?? "POST", (ResolvedMetadataInvoicesMCP_PreviewPlan as {path?: string}).path ?? "/v1/invoices/preview-plan")
  if (true && options.mcp) registerTransport("mcp", "", (ResolvedMetadataInvoicesMCP_PreviewPlan as {toolName?: string}).toolName ?? "invoices_preview_plan")
  Fault.declare(ErrorsInvoices, (MetadataInvoicesHTTP_ListPlans as { declaredErrors?: readonly string[] }).declaredErrors ?? DeclaredInvoicesHTTP_ListPlans)
  Fault.declare(ErrorsInvoices, (MetadataInvoicesHTTP_Preview as { declaredErrors?: readonly string[] }).declaredErrors ?? DeclaredInvoicesHTTP_Preview)
  Fault.declare(ErrorsInvoices, (MetadataInvoicesMCP_PreviewPlan as { declaredErrors?: readonly string[] }).declaredErrors ?? DeclaredInvoicesMCP_PreviewPlan)

  const graph = Groot.reachable(Application.modules, [...(true && options.http || false && options.mcp ? [InvoicesInbound_PlanLister] : []), ...(false && options.http || false && options.mcp ? [InvoicesInbound_Plans] : []), ...(false && options.http || false && options.mcp ? [InvoicesInbound_Preview] : []), ...(true && options.http || false && options.mcp ? [InvoicesInbound_Preview] : []), ...(false && options.http || true && options.mcp ? [InvoicesInbound_Preview, InvoicesInbound_PlanSplitter] : [])], [{ provider: InvoicesInbound_PlanLister, requires: [InvoicesOutbound_PlanStore] }])
  const context = yield* Layer.build(Layer.provide(graph, Layer.mergeAll(Layer.succeed(Settings, store.service))))
  return { operations: [
  { feature: "invoices", name: "list-plans", http: true && options.http, mcp: false && options.mcp, contract: { input: InputInvoicesHTTP_ListPlans, output: OutputInvoicesHTTP_ListPlans, ...ResolvedMetadataInvoicesHTTP_ListPlans }, dependencies: ["operation:invoices/plan-lister"], faults: ErrorsInvoices, declaredErrors: (MetadataInvoicesHTTP_ListPlans as { declaredErrors?: readonly string[] }).declaredErrors ?? DeclaredInvoicesHTTP_ListPlans, execute: (value: Parameters<typeof HandlerInvoicesHTTP_ListPlans>[1]) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.gen(function* () { const servicePlanLister = yield* InvoicesInbound_PlanLister; return yield* HandlerInvoicesHTTP_ListPlans(servicePlanLister, value) }), Context.add(context, Settings, pinned))) },
  { feature: "invoices", name: "plans", http: false && options.http, mcp: false && options.mcp, execute: (value: string) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.as(InvoicesInbound_Plans, ""), Context.add(context, Settings, pinned))) },
  { feature: "invoices", name: "preview", http: false && options.http, mcp: false && options.mcp, execute: (value: string) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.as(InvoicesInbound_Preview, ""), Context.add(context, Settings, pinned))) },
  { feature: "invoices", name: "preview", http: true && options.http, mcp: false && options.mcp, contract: { input: InputInvoicesHTTP_Preview, output: OutputInvoicesHTTP_Preview, ...ResolvedMetadataInvoicesHTTP_Preview }, dependencies: ["operation:invoices/preview"], faults: ErrorsInvoices, declaredErrors: (MetadataInvoicesHTTP_Preview as { declaredErrors?: readonly string[] }).declaredErrors ?? DeclaredInvoicesHTTP_Preview, execute: (value: Parameters<typeof HandlerInvoicesHTTP_Preview>[1]) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.gen(function* () { const servicePreview = yield* InvoicesInbound_Preview; return yield* HandlerInvoicesHTTP_Preview(servicePreview, value) }), Context.add(context, Settings, pinned))) },
  { feature: "invoices", name: "preview-plan", http: false && options.http, mcp: true && options.mcp, contract: { input: InputInvoicesMCP_PreviewPlan, output: OutputInvoicesMCP_PreviewPlan, ...ResolvedMetadataInvoicesMCP_PreviewPlan }, dependencies: ["operation:invoices/preview","operation:invoices/plan-splitter"], faults: ErrorsInvoices, declaredErrors: (MetadataInvoicesMCP_PreviewPlan as { declaredErrors?: readonly string[] }).declaredErrors ?? DeclaredInvoicesMCP_PreviewPlan, execute: (value: Parameters<typeof HandlerInvoicesMCP_PreviewPlan>[2]) => Effect.flatMap(store.service.pin, pinned => Effect.provide(Effect.gen(function* () { const servicePreview = yield* InvoicesInbound_Preview; const servicePlanSplitter = yield* InvoicesInbound_PlanSplitter; return yield* HandlerInvoicesMCP_PreviewPlan(servicePreview, servicePlanSplitter, value) }), Context.add(context, Settings, pinned))) }
  ], http: options.http, mcp: options.mcp }
}), { ...{ name: Application.name }, access: Application.access, limits: Application.limits, readiness: Application.readiness, telemetry: Application.telemetry, custom: Application.transports.custom })
