import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { once } from "node:events"
import { setTimeout as delay } from "node:timers/promises"
import { test } from "node:test"
import { Cause, Effect, Exit } from "effect"
import { Heimdall, makeHeimdall, type RuntimeOptions } from "@techsavvyash/heimdall-sdk/effect"
import * as Access from "../src/access.ts"
import { application, transports } from "../src/providers.ts"

const operation = "operation:documents/read"
const options = { clientId: "web", mcpClientId: "agent", workspace: "north", permissions: { [operation]: "document.read" } }
const credentials = (bearer: string, transport: Access.Credentials["transport"] = "http"): Access.Credentials =>
  ({ bearer, transport, requestedWorkspace: "north", peer: "127.0.0.1", proxied: false })

// Verify both official SDK acquisition forms and application declaration typing.
const fromSDK = (optionsForSDK: RuntimeOptions) => application({
  name: "documents", modules: [], transports: transports(),
  access: Access.heimdallEffect(makeHeimdall("{}", "{}", optionsForSDK), options),
})
const fromService = Effect.gen(function* () {
  const client = yield* Heimdall
  return Access.heimdallEffect(Effect.succeed(client), options)
})
void fromSDK
void fromService

test("native Heimdall scope owns one client, preserves actors and binds both clients without activity", async () => {
  const events: string[] = []
  const httpActor = { subject: "same", issuer: "issuer", clientId: "web", opaque: "private-actor" }
  const mcpActor = { ...httpActor, clientId: "agent" }
  const client = Effect.acquireRelease(Effect.sync(() => {
    events.push("open")
    return {
      authenticate: (request: {clientId: string; handle: string}, call: {activity: false}) => Effect.sync(() => {
        assert.equal(call.activity, false)
        events.push(request.clientId + ":" + request.handle)
        return request.handle === "web-session" ? httpActor : mcpActor
      }),
      tenant: (workspace: string) => Effect.sync(() => {
        assert.equal(workspace, "north")
        events.push("tenant")
        return {
          require: (received: typeof httpActor, permission: string) => Effect.sync(() => {
            assert.ok(received === httpActor || received === mcpActor)
            assert.equal(permission, "document.read")
            events.push("require:" + received.clientId)
          }),
        }
      }),
    }
  }), () => Effect.sync(() => { events.push("close") }))
  const declaration = Access.heimdallEffect(client, { ...options, stdioSession: Effect.succeed("mcp-session") })
  assert.equal(events.length, 0)
  await Effect.runPromise(Effect.scoped(Effect.gen(function* () {
    const policy = yield* Access.acquire(declaration)
    assert.ok(policy && Access.bindsSessionCredential(policy))
    const http = yield* Access.check(policy, credentials("web-session"), [operation])
    const mcp = yield* Access.check(policy, credentials("mcp-session", "mcp"), [])
    assert.deepEqual(http, { allowed: true, principal: { subject: "same", workspace: "north" } })
    assert.ok(mcp.allowed)
    assert.equal((yield* Access.authorize(policy, mcp.principal, [operation])).allowed, true)
    assert.equal((yield* Access.check(policy, credentials("", "mcp-stdio"), [operation])).allowed, true)
    const wrong = yield* Access.check(policy, credentials("web-session", "mcp"), [operation])
    assert.ok(!wrong.allowed && wrong.status === 403)
    assert.ok(!events.includes("close"))
  })))
  assert.deepEqual(events, ["open", "tenant", "web:web-session", "require:web", "agent:mcp-session", "require:agent",
    "agent:mcp-session", "require:agent", "agent:web-session", "close"])
})

test("native Heimdall sanitizes startup errors, defects and unbound clients", async () => {
  for (const client of [
    Effect.fail(new Error("private connection string")),
    Effect.die(new Error("private SDK defect")),
    Effect.succeed({ tenant: () => Effect.succeed({ require: () => Effect.void }) }),
  ]) {
    const acquired = Effect.scoped(Access.acquire(Access.heimdallEffect(client, options)))
    await assert.rejects(() => Effect.runPromise(acquired), /^Error: Heimdall access initialization failed$/)
  }
  const invalidTenant = {
    authenticate: () => Effect.succeed({ subject: "a", issuer: "i", clientId: "web" }),
    tenant: () => Effect.fail(new Error("private tenant dependency")),
  }
  await assert.rejects(() => Effect.runPromise(Effect.scoped(Access.acquire(Access.heimdallEffect(Effect.succeed(invalidTenant), options)))),
    /^Error: Heimdall access initialization failed$/)
})

test("the real Heimdall SDK rejects malformed deployment before borrowing any port", async () => {
  let borrowedCalls = 0
  let rejected = 0
  const forbiddenPort = async (): Promise<never> => {
    borrowedCalls++
    throw new Error("private borrowed port")
  }
  const runtimeOptions: RuntimeOptions = {
    policyVersion: "test",
    credentials: { clientSecret: forbiddenPort, openfgaKey: forbiddenPort },
    storage: {
      productId: "documents", environment: "test", ready: forbiddenPort,
      identity: { check: forbiddenPort, invalidate: forbiddenPort }, appendAudit: forbiddenPort,
    },
  }
  const client = makeHeimdall('{"credential":"private malformed deployment"', "{}", runtimeOptions).pipe(
    Effect.tapError(() => Effect.sync(() => { rejected++ })),
  )
  const policy = Access.heimdallEffect(client, options)
  assert.equal(rejected, 0)
  await assert.rejects(() => Effect.runPromise(Effect.scoped(Access.acquire(policy))),
    /^Error: Heimdall access initialization failed$/)
  assert.equal(rejected, 1)
  assert.equal(borrowedCalls, 0)
})

test("Heimdall SDK scope cleanup redacts defects without dropping interruption", async () => {
  const client = Effect.acquireRelease(Effect.succeed({
    authenticate: () => Effect.succeed({ subject: "a", issuer: "i", clientId: "web" }),
    tenant: () => Effect.succeed({ require: () => Effect.void }),
  }), () => Effect.die(new Error("private SDK cleanup detail")))
  const policy = Access.heimdallEffect(client, options)
  const acquire = Access.acquire(policy)
  const closed = await Effect.runPromiseExit(Effect.scoped(acquire))
  assert.ok(Exit.isFailure(closed))
  assert.deepEqual(closed.cause.reasons.filter(Cause.isDieReason).map(reason => String(reason.defect)),
    ["Error: Heimdall access cleanup failed"])
  const interrupted = await Effect.runPromiseExit(Effect.scoped(Effect.andThen(acquire, Effect.interrupt)))
  assert.ok(Exit.isFailure(interrupted) && Cause.hasInterrupts(interrupted.cause))
  assert.deepEqual(interrupted.cause.reasons.filter(Cause.isDieReason).map(reason => String(reason.defect)),
    ["Error: Heimdall access cleanup failed"])
})

test("native SDK authentication and authorization preserve interruption", async () => {
  for (const phase of ["startup", "authentication", "authorization"]) {
    const client = phase === "startup" ? Effect.interrupt : Effect.succeed({
      authenticate: () => phase === "authentication" ? Effect.interrupt : Effect.succeed({ subject: "a", issuer: "i", clientId: "web" }),
      tenant: () => Effect.succeed({ require: () => Effect.interrupt }),
    })
    const result = await Effect.runPromiseExit(Effect.scoped(Effect.gen(function* () {
      const policy = yield* Access.acquire(Access.heimdallEffect(client, options))
      assert.ok(policy)
      return yield* Access.check(policy, credentials("web-session"), [operation])
    })))
    assert.ok(Exit.isFailure(result) && Cause.hasInterruptsOnly(result.cause))
  }
})

test("host resolves one scoped Heimdall policy for HTTP, MCP and custom routes", { timeout: 10000 }, async t => {
  const module = new URL("../src/index.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `
    import { Effect } from "effect"
    import { HttpServerResponse } from "effect/http"
    import { Access, Custom, run } from ${JSON.stringify(module)}
    const sdk = Effect.acquireRelease(Effect.sync(() => {
      console.log("session-client acquired")
      return {
        authenticate: ({clientId, handle}, {activity}) => !activity && handle === clientId + "-session"
          ? Effect.succeed({subject:"actor", issuer:"issuer", clientId})
          : Effect.fail({code:"unauthenticated"}),
        tenant: () => Effect.succeed({require: () => Effect.void}),
      }
    }), () => Effect.sync(() => console.log("session-client released")))
    const access = Access.heimdallEffect(sdk, {
      clientId:"web", mcpClientId:"agent", workspace:"north",
      permissions: {"operation:documents/read":"document.read","operation:documents/custom":"document.custom"},
    })
    run([{feature:"documents",name:"read",http:true,mcp:true,execute:Effect.succeed}], {access,
      custom:[Custom.authorized("events",[{method:"GET",path:"/extra",operation:"operation:documents/custom",
        handler:Effect.succeed(HttpServerResponse.text("authenticated"))}])],
    })
  `], {
    env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", GROOT_MCP_STDIO: "false", GROOT_ENV: "development" },
    stdio: ["ignore", "pipe", "pipe"],
  })
  const closed = once(child, "close")
  t.after(async () => {
    if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL")
    await closed
  })
  let logs = ""
  child.stdout!.on("data", chunk => { logs += chunk })
  child.stderr!.on("data", chunk => { logs += chunk })
  let address: string | undefined
  for (let attempt = 0; attempt < 100; attempt++) {
    address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(logs)?.[1]
    if (address || child.exitCode !== null) break
    await delay(40)
  }
  assert.ok(address, logs)
  const http = await fetch(address + "/v1/documents/read", {
    method: "POST", headers: { authorization: "Bearer web-session", "content-type": "application/json" },
    body: JSON.stringify({ value: "read" }),
  })
  assert.equal(http.status, 200)
  assert.deepEqual(await http.json(), { result: "read" })
  const custom = await fetch(address + "/extra", { headers: { authorization: "Bearer web-session" } })
  assert.equal(await custom.text(), "authenticated")
  const mcp = await fetch(address + "/mcp", {
    method: "POST",
    headers: { authorization: "Bearer agent-session", "content-type": "application/json", accept: "application/json, text/event-stream" },
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "initialize", params: {
      protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "test", version: "1" },
    } }),
  })
  assert.equal(mcp.status, 200)
  assert.ok(mcp.headers.get("mcp-session-id"))
  await mcp.text()
  child.kill("SIGTERM")
  assert.deepEqual(await closed, [0, null], logs)
  assert.equal(logs.match(/session-client acquired/g)?.length, 1)
  assert.equal(logs.match(/session-client released/g)?.length, 1)
})
