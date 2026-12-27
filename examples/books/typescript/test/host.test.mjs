import { test } from "node:test"
import assert from "node:assert/strict"
import { spawn, spawnSync } from "node:child_process"
import { createServer } from "node:net"
import { mkdtempSync, readFileSync, rmSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { once } from "node:events"
import { setTimeout as delay } from "node:timers/promises"

const cleanEnv = () =>
  Object.fromEntries(
    Object.entries(process.env).filter(
      ([key]) => !key.startsWith("GROOT_") && !key.startsWith("PG") &&
        key !== "BOOKS_TEST_HTTP_SESSION" && key !== "BOOKS_TEST_MCP_SESSION",
    ),
  )

const selector = "GROOT_INVOICES__CATALOG__PROVIDER"
const credential = "GROOT_INVOICES__POSTGRES__DSN"

test("HTTP and MCP expose the same scoped Books services", async (t) => {
  const selected = process.env[selector]
  const dsn = process.env.GROOT_TEST_POSTGRES
  assert.ok(
    !selected || selected === "memory" || selected === "postgres",
    selector + " must select memory or postgres",
  )
  const providers = selected ? [selected] : ["memory"]
  if (!selected && dsn) providers.push("postgres")
  for (const provider of providers) {
    await t.test(provider, { timeout: 20000 }, (t) => {
      if (provider === "postgres" && !dsn)
        assert.fail(
          "set GROOT_TEST_POSTGRES to a migrated disposable Books test database to test the postgres provider",
        )
      return exerciseBooks(t, provider, provider === "postgres" ? dsn : "")
    })
  }
})

async function exerciseBooks(t, provider, dsn) {
  const archivedSpec = JSON.parse(readFileSync("api/openapi.json", "utf8"))
  const protectedAccess = Boolean(archivedSpec.components?.securitySchemes?.GrootBearer)
  const httpSession = protectedAccess ? process.env.BOOKS_TEST_HTTP_SESSION : undefined
  const mcpSession = protectedAccess ? process.env.BOOKS_TEST_MCP_SESSION : undefined
  if (protectedAccess) {
    for (const [name, value] of [["BOOKS_TEST_HTTP_SESSION", httpSession], ["BOOKS_TEST_MCP_SESSION", mcpSession]]) {
      assert.ok(value && /^[A-Za-z0-9_-]{1,128}$/.test(value), `set ${name} to a valid local test session`)
    }
  }
  const httpAuth = httpSession ? { authorization: `Bearer ${httpSession}` } : {}
  const mcpAuth = mcpSession ? { authorization: `Bearer ${mcpSession}` } : {}
  const directory = mkdtempSync(join(tmpdir(), "books-settings-"))
  t.after(() => rmSync(directory, { recursive: true }))
  const socket = createServer()
  await new Promise((resolve) => socket.listen(0, "127.0.0.1", resolve))
  const { port } = socket.address()
  await new Promise((resolve) => socket.close(resolve))
  const base = `http://127.0.0.1:${port}`,
    child = spawn(process.execPath, ["dist/index.js"], {
      env: {
        ...cleanEnv(),
        GROOT_ADDR: `127.0.0.1:${port}`,
        GROOT_ENV: "test",
        PGPASSFILE: join(directory, "pgpass"),
        [selector]: provider,
        [credential]: dsn,
      },
      stdio: ["ignore", "pipe", "pipe"],
    })
  let logs = ""
  child.stdout.on("data", (chunk) => (logs += chunk))
  child.stderr.on("data", (chunk) => (logs += chunk))
  const exit = once(child, "exit")
  t.after(async () => {
    if (child.exitCode === null && child.signalCode === null)
      child.kill("SIGKILL")
    await exit
  })
  let ready = false
  for (let i = 0; i < 100 && !ready; i++) {
    try {
      ready = (await fetch(base + "/healthz")).ok
    } catch {}
    if (child.exitCode !== null) break
    if (!ready) await delay(50)
  }
  const debugLogs = () => [dsn, httpSession, mcpSession].filter(Boolean)
    .sort((a, b) => b.length - a.length)
    .reduce((text, secret) => text.replaceAll(secret, "[redacted]"), logs)
  assert.ok(ready, debugLogs())
  if (protectedAccess) {
    const anonymousHTTP = await fetch(base + "/v1/payment-plans")
    assert.equal(anonymousHTTP.status, 401)
    const anonymousMCP = await fetch(base + "/mcp", {
      method: "POST",
      headers: { "content-type": "application/json", accept: "application/json, text/event-stream" },
      body: JSON.stringify({jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}}),
    })
    assert.equal(anonymousMCP.status, 401)
  }
  const authorizedFetch = (path, options) =>
    fetch(base + path, { ...options, redirect: "error" })
  const post = (body) =>
    authorizedFetch("/v1/invoices/preview", {
      method: "POST",
      headers: { "content-type": "application/json", ...httpAuth },
      body: JSON.stringify(body),
    })
  let result = await post({ quantity: 12, unit_price_paise: 10000 })
  assert.equal(result.status, 200)
  assert.deepEqual(await result.json(), {
    subtotal_paise: 120000,
    discount_paise: 6000,
    total_paise: 114000,
  })
  for (const body of [
    { quantity: 0, unit_price_paise: 1 },
    { quantity: 1.5, unit_price_paise: 1 },
    { quantity: 1, unit_price_paise: 1000000001 },
    { quantity: 1, unit_price_paise: 1, extra: true },
    { quantity: 1 },
  ])
    assert.equal((await post(body)).status, 422, JSON.stringify(body))
  result = await authorizedFetch("/v1/payment-plans", { headers: httpAuth })
  assert.equal(result.status, 200)
  assert.deepEqual(await result.json(), { counts: [1, 3] })
  const docs = await authorizedFetch("/openapi.json", { headers: httpAuth })
  assert.equal(docs.status, protectedAccess ? 404 : 200)
  const spec = protectedAccess ? archivedSpec : await docs.json()
  assert.equal(spec.info.title, JSON.parse(readFileSync("package.json", "utf8")).name)
  assert.equal(
    spec.paths["/v1/invoices/preview"].post.operationId,
    "previewInvoice",
  )
  assert.equal(
    spec.paths["/v1/payment-plans"].get.operationId,
    "listPaymentPlans",
  )
  if (protectedAccess) assert.deepEqual(spec.security, [{ GrootBearer: [] }])
  else assert.deepEqual(spec, archivedSpec)
  const headers = {
      "content-type": "application/json",
      accept: "application/json, text/event-stream",
      ...mcpAuth,
    },
    rpc = (body) =>
      authorizedFetch("/mcp", {
        method: "POST",
        headers,
        body: JSON.stringify(body),
      })
  const init = await rpc({
    jsonrpc: "2.0",
    id: 1,
    method: "initialize",
    params: {
      protocolVersion: "2025-11-25",
      clientInfo: { name: "test", version: "1" },
      capabilities: {},
    },
  })
  assert.equal(init.status, 200)
  headers["mcp-session-id"] = init.headers.get("mcp-session-id")
  headers["mcp-protocol-version"] = "2025-11-25"
  await rpc({ jsonrpc: "2.0", method: "notifications/initialized" })
  const listing = await (
    await rpc({ jsonrpc: "2.0", id: 2, method: "tools/list", params: {} })
  ).json()
  const tool = listing.result.tools.find(
    (item) => item.name === "preview_payment_plan",
  )
  assert.ok(tool)
  assert.equal(tool.annotations.readOnlyHint, true)
  assert.equal(
    tool._meta["groot.dev/operationId"],
    "operation:invoices/preview-plan",
  )
  assert.equal(tool.outputSchema.properties.instalments_paise.minItems, 1)
  assert.equal(tool.outputSchema.properties.instalments_paise.maxItems, 120)
  assert.deepEqual(
    listing.result,
    JSON.parse(readFileSync("api/mcp.json", "utf8")),
  )
  const call = async (args) =>
    (
      await (
        await rpc({
          jsonrpc: "2.0",
          id: 3,
          method: "tools/call",
          params: { name: "preview_payment_plan", arguments: args },
        })
      ).json()
    ).result
  let output = await call({ units: 12, price_paise: 10000, payments: 3 })
  assert.deepEqual(output.structuredContent, {
    total_paise: 114000,
    instalments_paise: [38000, 38000, 38000],
  })
  for (const [args, code] of [
    [{ units: 0, price_paise: 1, payments: 1 }, "invoices.invalid_line"],
    [
      { units: 1, price_paise: 100, payments: 2 },
      "invoices.plan_unavailable",
    ],
  ]) {
    output = await call(args)
    assert.equal(output.isError, true)
    assert.equal(output._meta?.["groot.dev/code"], code)
    assert.equal(JSON.parse(output.content[0].text).code, code)
  }
  child.kill("SIGTERM")
  assert.deepEqual(await exit, [0, null], debugLogs())
  if (dsn)
    assert.ok(!logs.includes(dsn), "PostgreSQL credential appeared in host logs")
  for (const secret of [httpSession, mcpSession].filter(Boolean))
    assert.ok(!logs.includes(secret), "test session appeared in host logs")
}

test(
  "postgres selection requires a configured credential before acquiring services",
  { timeout: 15000 },
  () => {
    const result = spawnSync(process.execPath, ["dist/index.js"], {
      env: {
        ...cleanEnv(),
        GROOT_ENV: "test",
        [selector]: "postgres",
        [credential]: "",
      },
      encoding: "utf8",
      timeout: 10000,
    })
    assert.notEqual(result.status, 0)
    assert.match(result.stderr + result.stdout, /invoices.postgres.dsn/)
  },
)
