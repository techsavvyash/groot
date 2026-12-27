import { createWriteStream, type WriteStream } from "node:fs"
import { Cause, Clock, Effect, Exit, Metric, Option, Result } from "effect"
import * as Fault from "./fault.ts"

export type Transport = "http" | "mcp"
export interface Observation { readonly operation: string; readonly transport: Transport; readonly outcome: "success" | "rejected" | "failed"; readonly code?: string; readonly durationSeconds: number }
const operationSpan = "groot.operation"
export const duration = Metric.histogram("groot.operation.duration", { description: "Operation duration in seconds", attributes: { unit: "s" }, boundaries: [0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10] })
let live: WriteStream | undefined
let blocked = false
let disabled = false
function emit(observation: Observation): void {
  if (disabled || blocked || process.env.GROOT_LIVE_FD !== "3" || process.env.GROOT_ENV === "production") return
  try {
    if (!live) {
      live = createWriteStream("", { fd: 3, autoClose: false })
      live.on("error", () => { disabled = true })
      live.on("drain", () => { blocked = false })
    }
    if (!live.write(JSON.stringify(observation) + "\n")) blocked = true
  } catch { disabled = true }
}
/** One bounded observation around the final result of an inbound operation. */
export function observe<A, E, R>(
  operation: string,
  transport: Transport,
  effect: Effect.Effect<A, E, R>,
  classify: (cause: Cause.Cause<E>) => Fault.PublicFault,
  classifyResult?: (value: A) => Fault.PublicFault | undefined
): Effect.Effect<A, E, R> {
  return Effect.uninterruptibleMask(restore => Effect.gen(function* () {
    const started = performance.now()
    const span = yield* Effect.makeSpan(operationSpan, { attributes: { "operation.id": operation, transport } })
    const result = yield* Effect.exit(restore(Effect.interruptible(Effect.withParentSpan(effect, span))))
    // Both hosts can successfully encode a rejected or failed operation.
    const fault = Exit.isSuccess(result) ? classifyResult?.(result.value)
      : Cause.hasInterruptsOnly(result.cause)
      ? { code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" as const }
      : classify(result.cause)
    const outcome = fault?.outcome ?? "success", seconds = Math.max(0, (performance.now() - started) / 1000)
    const observation: Observation = { operation, transport, outcome, ...(fault ? { code: fault.code } : {}), durationSeconds: seconds }
    const attributes: Record<string, string> = { "operation.id": operation, transport, outcome }
    if (fault) attributes["error.code"] = fault.code
    if (fault?.outcome === "failed") attributes["error.type"] = fault.code
    // Keep trace and histogram labels consistent with the shared IR contract.
    for (const [key, value] of Object.entries(attributes)) span.attribute(key, value)
    yield* Metric.update(Metric.withAttributes(duration, attributes), seconds)
    emit(observation)
    const now = yield* Clock.currentTimeNanos
    span.end(now, fault?.outcome === "failed" ? Exit.fail(new Error(fault.code)) : Exit.succeed(undefined))
    return yield* Exit.isSuccess(result) ? Effect.succeed(result.value) : Effect.failCause(result.cause)
  }))
}

export function classifyCause<E>(cause: Cause.Cause<E>, definitions: readonly Fault.Definition[], declared: readonly string[]): Fault.PublicFault {
  const failure = Cause.findFail(cause)
  return Fault.classify(Result.isSuccess(failure) ? failure.success.error : undefined, definitions, declared)
}

const boundaryID = /^[A-Za-z0-9_][A-Za-z0-9_.-]*(\/[A-Za-z0-9_][A-Za-z0-9_.-]*)*(?![\s\S])/

function validBoundaryID(id: string, prefix: string): boolean {
  return typeof id === "string" && id.length <= 160 && id.startsWith(prefix) && boundaryID.test(id.slice(prefix.length))
}

function withBoundary<A, E, R>(name: string, attributes: Record<string, string>, effect: Effect.Effect<A, E, R>): Effect.Effect<A, E, R> {
  return Effect.uninterruptibleMask(restore => Effect.gen(function* () {
    const parent = yield* Effect.option(Effect.currentParentSpan)
    if (Option.isNone(parent)) return yield* restore(effect)
    const span = yield* Effect.makeSpan(name, { attributes, parent: parent.value })
    const result = yield* Effect.exit(restore(Effect.withParentSpan(effect, span)))
    const succeeded = Exit.isSuccess(result)
    span.attribute("outcome", succeeded ? "success" : "failed")
    const now = yield* Clock.currentTimeNanos
    // Keep business results and failure details out of the tracer.
    span.end(now, succeeded ? Exit.succeed(undefined) : Exit.failCause(Cause.empty))
    return yield* result
  }))
}

/** Trace a declared workflow step under the current span. */
export function withStep<A, E, R>(workflowID: string, stepID: string, effect: Effect.Effect<A, E, R>): Effect.Effect<A, E, R> {
  if (!validBoundaryID(workflowID, "workflow:") || !validBoundaryID(stepID, "step:")) return effect
  return withBoundary("groot.workflow.step", { "workflow.id": workflowID, "step.id": stepID }, effect)
}

/** Trace an adapter's declared read or write under the current span. */
export function withStorage<A, E, R>(storageID: string, action: "read" | "write", effect: Effect.Effect<A, E, R>): Effect.Effect<A, E, R> {
  if (!validBoundaryID(storageID, "storage:") || (action !== "read" && action !== "write")) return effect
  return withBoundary("groot.storage", { "storage.id": storageID, "storage.action": action }, effect)
}

export const Telemetry = Object.freeze({ withStep, withStorage })
