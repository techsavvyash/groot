import assert from "node:assert/strict"
import { test } from "node:test"
import { once } from "node:events"
import { Cause, Deferred, Effect, Exit, Fiber, Metric } from "effect"
import { Telemetry } from "../src/index.ts"
import { duration, observe } from "../src/telemetry.ts"

test("records one bounded observation for success and failure", async () => {
  const registry = new Map()
  const fault = { code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" as const }
  const program = Effect.gen(function* () {
    yield* observe("operation:payments/create", "http", Effect.succeed("ok"), () => fault)
    yield* Effect.ignore(observe("operation:payments/create", "http", Effect.fail("private-value"), () => fault))
    const ok = yield* Metric.value(Metric.withAttributes(duration, { "operation.id": "operation:payments/create", transport: "http", outcome: "success" }))
    const failed = yield* Metric.value(Metric.withAttributes(duration, { "operation.id": "operation:payments/create", transport: "http", outcome: "failed", "error.code": "groot.internal", "error.type": "groot.internal" }))
    return { ok, failed }
  })
  const result = await Effect.runPromise(Effect.provideService(program, Metric.MetricRegistry, registry))
  assert.equal(result.ok.count, 1)
  assert.equal(result.failed.count, 1)
  assert.ok(!JSON.stringify([...registry]).includes("private-value"))
})

test("optional live descriptor receives only bounded operation fields", async () => {
  const { spawn } = await import("node:child_process")
  const source = new URL("../src/telemetry.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `import { Effect } from "effect"; import { observe } from ${JSON.stringify(source)}; await Effect.runPromise(observe("operation:payments/create", "mcp", Effect.succeed("private-request"), () => ({code:"groot.internal",message:"Internal error",status:500,outcome:"failed"})))`], { env: { ...process.env, GROOT_LIVE_FD: "3", GROOT_ENV: "development" }, stdio: ["ignore", "pipe", "pipe", "pipe"] })
  let output = ""
  child.stdio[3]!.on("data", chunk => { output += chunk })
  const [status] = await once(child, "exit")
  assert.equal(status, 0)
  const event = JSON.parse(output)
  assert.equal(event.operation, "operation:payments/create")
  assert.equal(event.transport, "mcp")
  assert.equal(event.outcome, "success")
  assert.equal(typeof event.durationSeconds, "number")
  assert.ok(!output.includes("private-request"))
})

test("native Effect telemetry exports bounded spans and metrics to in-memory OpenTelemetry exporters", async () => {
  const NodeSdk = await import("@effect/opentelemetry/NodeSdk")
  const { InMemorySpanExporter, SimpleSpanProcessor } = await import("@opentelemetry/sdk-trace")
  const { InMemoryMetricExporter, PeriodicExportingMetricReader, AggregationTemporality } = await import("@opentelemetry/sdk-metrics")
  const spans = new InMemorySpanExporter()
  const metrics = new InMemoryMetricExporter(AggregationTemporality.CUMULATIVE)
  const reader = new PeriodicExportingMetricReader({ exporter: metrics, exportIntervalMillis: 60000 })
  const layer = NodeSdk.layer(() => ({ resource: { serviceName: "test" }, spanProcessor: new SimpleSpanProcessor({ exporter: spans }), metricReader: reader }))
  const fault = { code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" as const }
  let retries = 0
  const program = Effect.gen(function* () {
    yield* observe("operation:payments/create", "http", Effect.retry(Effect.suspend(() => ++retries < 3 ? Effect.fail("private-retry") : Effect.succeed("ok")), { times: 2 }), () => fault)
    yield* Effect.ignore(observe("operation:payments/reject", "http", Effect.fail("private-request"), () => ({
      code: "payments.invalid", message: "Invalid payment", status: 400, outcome: "rejected" as const
    })))
    yield* Effect.ignore(observe("operation:payments/create", "mcp", Effect.fail("groot.internal"), () => fault))
    yield* Effect.promise(() => reader.forceFlush())
    return { spans: spans.getFinishedSpans(), metrics: metrics.getMetrics() }
  })
  const data = await Effect.runPromise(Effect.provide(program, layer))
  assert.equal(retries, 3)
  assert.equal(data.spans.filter(span => span.name === "groot.operation").length, 3)
  const success = data.spans.find(span => span.attributes.outcome === "success")!
  assert.equal(success.attributes["operation.id"], "operation:payments/create")
  assert.equal(success.attributes["error.code"], undefined)
  assert.equal(success.attributes["error.type"], undefined)
  const rejected = data.spans.find(span => span.attributes.outcome === "rejected")!
  assert.equal(rejected.attributes["operation.id"], "operation:payments/reject")
  assert.equal(rejected.attributes["error.code"], "payments.invalid")
  assert.equal(rejected.attributes["error.type"], undefined)
  assert.notEqual(rejected.status.code, 2)
  const failed = data.spans.find(span => span.attributes.transport === "mcp")!
  assert.equal(failed.attributes.outcome, "failed")
  assert.equal(failed.attributes["error.code"], "groot.internal")
  assert.equal(failed.attributes["error.type"], "groot.internal")
  assert.equal(failed.status.code, 2)
  assert.ok(failed.events.length <= 1)

  assert.ok(JSON.stringify(data.metrics).includes("groot.operation.duration"))
  assert.ok(!JSON.stringify(data.spans.map(span => ({ attributes: span.attributes, events: span.events }))).includes("private-request"))
})


test("retries inside one operation produce one observation with exporters disabled", async () => {
  const registry = new Map(); let attempts = 0
  const operation = Effect.suspend(() => ++attempts < 3 ? Effect.fail("private-retry") : Effect.succeed("ok"))
  const fault = { code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" as const }
  const program = Effect.gen(function* () {
    assert.equal(yield* observe("operation:shipping/quote", "mcp", Effect.retry(operation, { times: 2 }), () => fault), "ok")
    return yield* Metric.value(Metric.withAttributes(duration, { "operation.id": "operation:shipping/quote", transport: "mcp", outcome: "success" }))
  })
  const metric = await Effect.runPromise(Effect.provideService(program, Metric.MetricRegistry, registry))
  assert.equal(attempts, 3); assert.equal(metric.count, 1)
  assert.ok(!JSON.stringify([...registry]).includes("private-retry"))
})

test("interrupted operation finalizes exactly one bounded observation", async () => {
  const registry = new Map()
  const fault = { code: "private-value", message: "private-value", status: 500, outcome: "failed" as const }
  const program = Effect.gen(function* () {
    yield* Effect.exit(Effect.timeout(observe("operation:shipping/quote", "http", Effect.never, () => fault), 25))
    return yield* Metric.value(Metric.withAttributes(duration, { "operation.id": "operation:shipping/quote", transport: "http", outcome: "failed", "error.code": "groot.internal", "error.type": "groot.internal" }))
  })
  const count = await Effect.runPromise(Effect.provideService(program, Metric.MetricRegistry, registry))
  assert.equal(count.count, 1); assert.ok(!JSON.stringify([...registry]).includes("private-value"))
})

test("interrupted operation ends its span exactly once", async () => {
  const NodeSdk = await import("@effect/opentelemetry/NodeSdk")
  const { InMemorySpanExporter, SimpleSpanProcessor } = await import("@opentelemetry/sdk-trace")
  const exporter = new InMemorySpanExporter()
  const layer = NodeSdk.layer(() => ({resource:{serviceName:"cancel-test"},spanProcessor:new SimpleSpanProcessor({exporter})}))
  const program = Effect.gen(function* () {
    yield* Effect.exit(Effect.timeout(observe("operation:shipping/quote", "mcp", Effect.never, () => ({code:"secret",message:"secret",status:500,outcome:"failed"})), 25))
    return exporter.getFinishedSpans().map(span => ({name:span.name,attributes:span.attributes,status:span.status}))
  })
  const spans = await Effect.runPromise(Effect.provide(program, layer))
  assert.equal(spans.length,1); assert.equal(spans[0]?.name,"groot.operation"); assert.equal(spans[0]?.attributes["error.type"],"groot.internal"); assert.doesNotMatch(JSON.stringify(spans),/secret/)
})

test("workflow and storage boundaries nest under an operation and sanitize exports", async () => {
  const NodeSdk = await import("@effect/opentelemetry/NodeSdk")
  const { InMemorySpanExporter, SimpleSpanProcessor } = await import("@opentelemetry/sdk-trace")
  const exporter = new InMemorySpanExporter()
  const layer = NodeSdk.layer(() => ({ resource: { serviceName: "boundary-test" }, spanProcessor: new SimpleSpanProcessor({ exporter }) }))
  const registry = new Map()
  const failure = { message: "private-sql" }
  const defect = new Error("private-dsn")
  const program = Effect.gen(function* () {
    assert.equal(yield* Telemetry.withStorage("storage:orphan", "read", Effect.succeed(42)), 42)
    yield* observe("operation:payments/create", "http", Effect.gen(function* () {
      yield* Telemetry.withStep("workflow:payments/create", "step:payments/create/store", Effect.gen(function* () {
        assert.equal(yield* Telemetry.withStorage("storage:payments/ledger", "read", Effect.succeed("private-result")), "private-result")
        const failed = yield* Effect.exit(Telemetry.withStorage("storage:payments/ledger", "write", Effect.fail(failure)))
        assert.ok(Exit.isFailure(failed))
        const reason = failed.cause.reasons[0]!
        assert.ok(Cause.isFailReason(reason))
        assert.equal(reason.error, failure)
        const died = yield* Effect.exit(Telemetry.withStorage("storage:payments/defect", "read", Effect.die(defect)))
        assert.ok(Exit.isFailure(died))
        const defectReason = died.cause.reasons[0]!
        assert.ok(Cause.isDieReason(defectReason))
        assert.equal(defectReason.defect, defect)
        const started = yield* Deferred.make<void>()
        const fiber = yield* Effect.forkChild(Telemetry.withStorage("storage:payments/slow", "write", Effect.andThen(Deferred.succeed(started, undefined), Effect.never)))
        yield* Deferred.await(started)
        yield* Fiber.interrupt(fiber)
        const exit = yield* Fiber.await(fiber)
        assert.ok(Exit.isFailure(exit) && Cause.hasInterruptsOnly(exit.cause))
      }))
      const invalid = Effect.succeed("private-invalid")
      assert.equal(Telemetry.withStep("workflow:payments", "step:private\n", invalid), invalid)
      assert.equal(Telemetry.withStorage("storage:" + "x".repeat(153), "read", invalid), invalid)
      assert.equal(Telemetry.withStorage("workflow:payments", "read", invalid), invalid)
      assert.equal(Telemetry.withStorage("storage:payments", "delete" as "write", invalid), invalid)
      assert.equal(yield* Telemetry.withStep("invalid", "step:payments/create", invalid), "private-invalid")
    }), () => ({ code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" }))
    const metric = yield* Metric.value(Metric.withAttributes(duration, { "operation.id": "operation:payments/create", transport: "http", outcome: "success" }))
    return { metric, spans: exporter.getFinishedSpans() }
  })
  const { metric, spans } = await Effect.runPromise(Effect.provide(Effect.provideService(program, Metric.MetricRegistry, registry), layer))
  assert.equal(metric.count, 1)
  assert.equal(registry.size, 1)
  assert.equal(spans.length, 6)
  const operation = spans.find(span => span.name === "groot.operation")!
  const step = spans.find(span => span.name === "groot.workflow.step")!
  assert.deepEqual({ ...step.attributes }, { "workflow.id": "workflow:payments/create", "step.id": "step:payments/create/store", outcome: "success" })
  assert.equal(step.parentSpanContext?.spanId, operation.spanContext().spanId)
  const storage = spans.filter(span => span.name === "groot.storage")
  assert.equal(storage.length, 4)
  assert.deepEqual(storage.map(span => span.attributes.outcome), ["success", "failed", "failed", "failed"])
  assert.deepEqual(storage.map(span => span.attributes["storage.action"]), ["read", "write", "read", "write"])
  for (const span of storage) assert.equal(span.parentSpanContext?.spanId, step.spanContext().spanId)
  for (const span of spans) {
    assert.equal(span.spanContext().traceId, operation.spanContext().traceId)
    assert.equal(span.events.length, 0)
    assert.doesNotMatch(JSON.stringify({ attributes: span.attributes, status: span.status }), /private-/)
  }
})
