import assert from "node:assert/strict"
import { spawn, spawnSync } from "node:child_process"
import { once } from "node:events"
import { request as httpRequest } from "node:http"
import { setTimeout } from "node:timers/promises"
import { test } from "node:test"
import { corsSnapshot, routeLimitsSnapshot } from "../src/http-options.ts"
import { HttpMiddleware } from "effect/http"
import { Groot } from "../src/index.ts"
test("CORS snapshots validate origins, headers, methods and immutable values", () => {
  const origins = ["https://ui.example", "http://localhost:3000"],
    methods = ["POST"],
    headers = ["X-Trace"]
  const snapshot = corsSnapshot(
    {
      allowedOrigins: origins,
      allowedMethods: methods,
      allowedHeaders: headers,
      exposedHeaders: ["X-Result"],
      allowCredentials: true,
      maxAgeSeconds: 86400,
    },
    false,
  )!
  origins[0] = "https://evil.example"
  methods[0] = "GET"
  headers[0] = "bad"
  assert.equal(snapshot.origins.has("https://ui.example"), true)
  assert.equal(snapshot.methods.has("POST"), true)
  assert.equal(snapshot.headers.has("x-trace"), true)
  for (const config of [
    { allowedOrigins: ["*"] },
    { allowedOrigins: ["https://UI.example"] },
    { allowedOrigins: ["https://ui.example/"] },
    { allowedOrigins: ["https://user@ui.example"] },
    { allowedOrigins: ["http://remote.example"] },
    { allowedOrigins: ["https://ui.example"], allowedHeaders: ["*"] },
    { allowedOrigins: ["https://ui.example"], allowedMethods: ["post"] },
    { allowedOrigins: ["https://ui.example"], maxAgeSeconds: 86401 },
    { allowedOrigins: ["https://ui.example"], maxAgeSeconds: -1 },
  ])
    assert.throws(() => corsSnapshot(config, false), /invalid CORS/)
  assert.throws(() => corsSnapshot({ allowedOrigins: ["http://localhost:3000"] }, true), /invalid CORS/)
  assert.throws(
    () => corsSnapshot({ allowedOrigins: ["https://ui.example"], allowedMethods: [] }, false),
    /invalid CORS/,
  )
  assert.equal(
    corsSnapshot({ allowedOrigins: ["https://ui.example"], allowedHeaders: [] }, false)!.headers.size,
    0,
  )
  for (const origin of ["https://ui.example.", "https://ui.example:0", "http://localhost:0"]) {
    assert.throws(() => corsSnapshot({ allowedOrigins: [origin] }, false), /invalid CORS/)
  }
  assert.throws(
    () => corsSnapshot({ allowedOrigins: ["https://ui.example", "https://ui.example"] }, false),
    /invalid CORS/,
  )
  const route = { bodyBytes: 8, requestTimeoutMs: 25 }
  const routes = routeLimitsSnapshot({ "POST /upload": route })!
  route.bodyBytes = 100
  assert.equal(routes["POST /upload"]?.bodyBytes, 8)
  assert.ok(Object.isFrozen(routes["POST /upload"]))
  const middleware = HttpMiddleware.make((app) => app)
  const applicationOrigins = ["https://ui.example"]
  const applicationMiddleware = [middleware]
  const applicationRoute = { bodyBytes: 9 }
  const application = Groot.application({
    name: "demo",
    modules: [],
    transports: Groot.transports(),
    httpMiddleware: applicationMiddleware,
    cors: { allowedOrigins: applicationOrigins },
    limits: { httpRoutes: { "POST /upload": applicationRoute } },
  })
  applicationOrigins[0] = "https://evil.example"
  applicationMiddleware.length = 0
  applicationRoute.bodyBytes = 100
  assert.equal(application.httpMiddleware?.[0], middleware)
  assert.deepEqual(application.cors?.allowedOrigins, ["https://ui.example"])
  assert.equal(application.limits?.httpRoutes?.["POST /upload"]?.bodyBytes, 9)
})
test(
  "CORS and native middleware wrap admission and route limits follow router precedence",
  { timeout: 20000 },
  async (t) => {
    const host = new URL("../src/host.ts", import.meta.url).href,
      access = new URL("../src/access.ts", import.meta.url).href,
      transports = new URL("../src/transports.ts", import.meta.url).href
    const script = `
    import { Effect, Stream } from "effect"
    import { HttpEffect, HttpServerRequest, HttpServerResponse } from "effect/http"
    import { run } from ${JSON.stringify(host)}
    import { Unauthenticated } from ${JSON.stringify(access)}
    import { Custom } from ${JSON.stringify(transports)}

    const access = {
      authenticate: credentials => credentials.bearer === "outage" ? Effect.fail(new Error("private"))
        : credentials.bearer === "good" ? Effect.succeed({ subject: "reader", workspace: "north" })
        : Effect.fail(new Unauthenticated()),
      authorize: (_principal, id) => Effect.succeed(id !== "operation:files/deny"),
    }
    const read = Effect.flatMap(HttpServerRequest.HttpServerRequest, request =>
      Effect.map(Stream.mkUint8Array(request.stream), bytes => HttpServerResponse.text(String(bytes.length))))
    const multipart = Effect.gen(function* () {
      const request = yield* HttpServerRequest.HttpServerRequest
      const parts = []
      yield* Stream.runForEach(request.multipartStream, part => Effect.gen(function* () {
        if (part._tag === "Field") parts.push(part.value)
        if (part._tag === "File") {
          const bytes = yield* Stream.mkUint8Array(part.content)
          parts.push(part.name, Buffer.from(bytes).toString("hex"))
        }
      }))
      return HttpServerResponse.jsonUnsafe(parts)
    })
    const slow = Effect.as(Effect.sleep(120), HttpServerResponse.text("done"))
    const busy = Effect.gen(function* () {
      console.log("busy-started")
      yield* Effect.sleep(150)
      return HttpServerResponse.text("done")
    })
    const modified = Effect.flatMap(HttpServerRequest.HttpServerRequest, request =>
      Effect.map(request.modify({ url: "/replacement" }).text, text => HttpServerResponse.text(text)))
    const route = (path, operation, handler = read) => ({ method: "POST", path, operation, handler })
    const custom = [Custom.authorized("files", [
      route("/upload/:id/files", "operation:files/upload"),
      route("/upload/me/files", "operation:files/private"),
      route("/small", "operation:files/small"),
      route("/slow", "operation:files/slow", slow),
      route("/slow-long", "operation:files/long", slow),
      route("/slow-short", "operation:files/short", slow),
      route("/busy", "operation:files/busy", busy),
      route("/modified", "operation:files/modified", modified),
      route("/multipart", "operation:files/multipart", multipart),
      route("/deny", "operation:files/deny"),
      { method: "GET", path: "/view", operation: "operation:files/view", handler: Effect.succeed(HttpServerResponse.text("view")) },
    ])]
    const middleware = label => app => Effect.gen(function* () {
      yield* HttpEffect.appendPreResponseHandler((_, response) => Effect.succeed(HttpServerResponse.setHeader(response, "vary", "Accept-Encoding")))
      return yield* Effect.map(app, response => HttpServerResponse.setHeader(response, "x-order", (response.headers["x-order"] ?? "") + label))
    })
    run([], {
      access, custom, httpMiddleware: [middleware("outer"), middleware("inner")],
      cors: { allowedOrigins: ["https://ui.example"], allowedMethods: ["POST"], allowCredentials: true, exposedHeaders: ["X-Order"], maxAgeSeconds: 60 },
      limits: { bodyBytes: 8, concurrent: 1, requestTimeoutMs: 80, httpRoutes: {
        "POST /upload/:id/files": { bodyBytes: 64 },
        "POST /upload/me/files": { bodyBytes: 4 },
        "POST /slow-long": { requestTimeoutMs: 300 },
        "POST /slow-short": { requestTimeoutMs: 25 },
        "POST /busy": { requestTimeoutMs: 300 },
        "POST /multipart": { bodyBytes: 2048 },
      } },
    })`
    const child = spawn(process.execPath, ["--input-type=module", "--eval", script], {
      env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", NO_COLOR: "1", GROOT_DEV_CORS_PROBE: "private-probe" },
      stdio: ["ignore", "pipe", "pipe"],
    })
    const exited = once(child, "exit")
    t.after(async () => {
      if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL")
      await exited
    })
    let logs = ""
    child.stdout.on("data", (chunk) => (logs += chunk))
    child.stderr.on("data", (chunk) => (logs += chunk))
    let address: string | undefined
    for (let i = 0; i < 100; i++) {
      address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(logs)?.[1]
      if (address) break
      await setTimeout(40)
    }
    assert.ok(address, logs)
    const origin = "https://ui.example"
    const preflight = await fetch(address + "/upload/abc/files", {
      method: "OPTIONS",
      headers: {
        origin,
        "access-control-request-method": "POST",
        "access-control-request-headers": "Authorization, Content-Type",
      },
    })
    assert.equal(preflight.status, 204)
    assert.equal(preflight.headers.get("access-control-allow-origin"), origin)
    assert.equal(preflight.headers.get("access-control-allow-credentials"), "true")
    assert.equal(preflight.headers.get("access-control-max-age"), "60")
    assert.equal(preflight.headers.get("x-order"), null)
    assert.match(preflight.headers.get("vary")!, /Origin/)
    assert.match(preflight.headers.get("vary")!, /Access-Control-Request-Headers/)
    const deniedPreflight = await fetch(address + "/upload/abc/files", {
      method: "OPTIONS",
      headers: { origin: "https://evil.example", "access-control-request-method": "POST" },
    })
    assert.equal(deniedPreflight.status, 403)
    const deniedMethod = await fetch(address + "/upload/abc/files", {
      method: "OPTIONS",
      headers: { origin, "access-control-request-method": "GET" },
    })
    assert.equal(deniedMethod.status, 403)
    const deniedHeader = await fetch(address + "/upload/abc/files", {
      method: "OPTIONS",
      headers: { origin, "access-control-request-method": "POST", "access-control-request-headers": "X-Evil" },
    })
    assert.equal(deniedHeader.status, 403)
    const malformed = await fetch(address + "/upload/abc/files", { method: "OPTIONS", headers: { origin } })
    assert.equal(malformed.status, 403)
    const lowercase = await fetch(address + "/upload/abc/files", {
      method: "OPTIONS",
      headers: { origin, "access-control-request-method": "post" },
    })
    assert.equal(lowercase.status, 403)
    const emptyHeader = await fetch(address + "/upload/abc/files", {
      method: "OPTIONS",
      headers: {
        origin,
        "access-control-request-method": "POST",
        "access-control-request-headers": "Authorization,,Content-Type",
      },
    })
    assert.equal(emptyHeader.status, 403)
    assert.equal(preflight.headers.get("access-control-allow-methods"), "POST")
    assert.equal(preflight.headers.get("access-control-allow-headers"), "Authorization, Content-Type")
    const disallowedSimple = await fetch(address + "/view", {
      headers: { origin, authorization: "Bearer good" },
    })
    assert.equal(disallowedSimple.status, 403)
    const sameOrigin = await fetch(address + "/view", {
      headers: { origin: address!, authorization: "Bearer good" },
    })
    assert.equal(sameOrigin.status, 200)
    const missing = await fetch(address + "/upload/abc/files", {
      method: "POST",
      headers: { origin },
      body: "abc",
    })
    assert.equal(missing.status, 401)
    assert.equal(missing.headers.get("access-control-allow-origin"), origin)
    assert.equal(missing.headers.get("x-order"), "innerouter")
    assert.match(missing.headers.get("vary")!, /Accept-Encoding/)
    assert.match(missing.headers.get("vary")!, /Origin/)
    const call = (path: string, body: string, extra: Record<string, string> = {}) =>
      fetch(address + path, {
        method: "POST",
        headers: { origin, authorization: "Bearer good", ...extra },
        body,
      })
    const allowed = await call("/upload/abc/files", "1234567890")
    assert.equal(allowed.status, 200)
    assert.equal(await allowed.text(), "10")
    const modifiedResponse = await call("/modified", "abc")
    assert.equal(await modifiedResponse.text(), "abc")
    const form = new FormData()
    form.set("title", "hello")
    form.set("attachment", new Blob([Uint8Array.of(0, 13, 10, 128, 255)]), "bill.bin")
    const multipartResponse = await fetch(address + "/multipart", {
      method: "POST",
      headers: { origin, authorization: "Bearer good" },
      body: form,
    })
    assert.equal(multipartResponse.status, 200)
    assert.deepEqual(await multipartResponse.json(), ["hello", "bill.bin", "000d0a80ff"])
    // The file alone fits, but the multipart envelope also counts.
    form.set("attachment", new Blob([new Uint8Array(2048)]), "bill.bin")
    const over = await fetch(address + "/multipart", {
      method: "POST",
      headers: { origin, authorization: "Bearer good" },
      body: form,
    })
    assert.equal(over.status, 413)
    assert.equal(over.headers.get("access-control-allow-origin"), origin)
    const forbidden = await call("/deny", "x")
    assert.equal(forbidden.status, 403)
    assert.equal(forbidden.headers.get("access-control-allow-origin"), origin)
    assert.equal(forbidden.headers.get("x-order"), "innerouter")
    const outage = await call("/small", "x", { authorization: "Bearer outage" })
    assert.equal(outage.status, 503)
    assert.equal(outage.headers.get("access-control-allow-origin"), origin)
    assert.equal(outage.headers.get("x-order"), "innerouter")
    const literal = await call("/upload/me/files", "12345")
    assert.equal(literal.status, 413)
    assert.equal(literal.headers.get("access-control-allow-origin"), origin)
    assert.equal(literal.headers.get("x-order"), "innerouter")
    assert.equal((await call("/small", "123456789")).status, 413)
    const chunked = await new Promise<{
      status: number | undefined
      headers: Record<string, string | string[] | undefined>
    }>((resolve, reject) => {
      const request = httpRequest(
        address + "/upload/me/files",
        { method: "POST", headers: { origin, authorization: "Bearer good", "transfer-encoding": "chunked" } },
        (res) => {
          res.resume()
          res.on("end", () => resolve({ status: res.statusCode, headers: res.headers }))
        },
      )
      request.on("error", reject)
      request.write("123")
      request.end("456")
    })
    assert.equal(chunked.status, 413)
    assert.equal(chunked.headers["access-control-allow-origin"], origin)
    assert.equal(chunked.headers["x-order"], "innerouter")
    assert.equal((await call("/slow", "x")).status, 504)
    assert.equal((await call("/slow-long", "x")).status, 200)
    assert.equal((await call("/slow-short", "x")).status, 504)
    const busy = call("/busy", "x")
    for (let i = 0; i < 100 && !logs.includes("busy-started"); i++) await setTimeout(5)
    assert.match(logs, /busy-started/)
    const overloaded = await call("/small", "x")
    assert.equal(overloaded.status, 429)
    assert.equal(overloaded.headers.get("access-control-allow-origin"), origin)
    assert.equal(overloaded.headers.get("x-order"), "innerouter")
    assert.equal((await busy).status, 200)
    const wrong = await call("/small", "x", { origin: "https://evil.example" })
    assert.equal(wrong.status, 403)
    assert.equal(wrong.headers.get("access-control-allow-origin"), null)
    const mcp = await fetch(address + "/mcp", {
      method: "OPTIONS",
      headers: { origin, "access-control-request-method": "POST" },
    })
    assert.equal(mcp.headers.get("access-control-allow-origin"), null)
    const health = await fetch(address + "/healthz", { headers: { origin } })
    assert.equal(health.headers.get("access-control-allow-origin"), null)
    const ready = await fetch(address + "/readyz", { headers: { "x-groot-dev-probe": "private-probe" } })
    assert.equal(ready.status, 200)
    assert.equal(ready.headers.get("x-groot-dev-origins"), "https://ui.example")
    assert.doesNotMatch(await ready.text(), /private-probe/)
    const wrongProbe = await fetch(address + "/readyz", { headers: { "x-groot-dev-probe": "wrong" } })
    assert.equal(wrongProbe.headers.get("x-groot-dev-origins"), null)
    const healthProbe = await fetch(address + "/healthz", { headers: { "x-groot-dev-probe": "private-probe" } })
    assert.equal(healthProbe.headers.get("x-groot-dev-origins"), null)
  },
)
test("unknown and malformed route limits fail at startup", () => {
  const host = new URL("../src/host.ts", import.meta.url).href
  for (const limits of [
    { httpRoutes: { "POST /missing": { bodyBytes: 1 } } },
    { httpRoutes: { "POST /v1/a/b": { bodyBytes: 0 } } },
    { httpRoutes: { "POST /v1/a/b": { bad: 1 } } },
  ]) {
    const script = `import {Effect} from "effect";import {run} from ${JSON.stringify(host)};run([{feature:"a",name:"b",http:true,mcp:false,execute:Effect.succeed}],{limits:${JSON.stringify(limits)}})`
    const result = spawnSync(process.execPath, ["--input-type=module", "--eval", script], {
      env: { ...process.env, GROOT_ADDR: "127.0.0.1:0" },
      encoding: "utf8",
      timeout: 5000,
    })
    assert.notEqual(result.status, 0)
    assert.match(result.stderr + result.stdout, /invalid HTTP route limit|unknown HTTP route limit/)
  }
})
test(
  "local CORS preserves direct-host restrictions and middleware reads stay bounded",
  { timeout: 15000 },
  async (t) => {
    const host = new URL("../src/host.ts", import.meta.url).href
    const transports = new URL("../src/transports.ts", import.meta.url).href
    const script = `
    import { Effect, Stream } from "effect"
    import { HttpServerRequest, HttpServerResponse } from "effect/http"
    import { run } from ${JSON.stringify(host)}
    import { Custom } from ${JSON.stringify(transports)}
    const middleware = app => Effect.gen(function* () {
      const request = yield* HttpServerRequest.HttpServerRequest
      if (request.method === "POST") {
        if (request.url === "/stream") yield* Stream.runCollect(request.stream)
        else yield* request.text
      }
      if (request.url === "/delay") yield* Effect.sleep(120)
      return yield* app
    })
    const custom = [Custom.authorized("files", ["/small", "/stream", "/delay"].map(path => ({
      method: "POST", path, operation: "operation:files/small", handler: Effect.succeed(HttpServerResponse.text("ok")),
    })))]
    run([], {
      custom, httpMiddleware: [middleware], cors: { allowedOrigins: ["http://localhost:3000"] },
      limits: { bodyBytes: 8, requestTimeoutMs: 500, httpRoutes: { "POST /delay": { requestTimeoutMs: 30 } } },
    })`
    const child = spawn(process.execPath, ["--input-type=module", "--eval", script], {
      env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", NO_COLOR: "1" },
      stdio: ["ignore", "pipe", "pipe"],
    })
    const exited = once(child, "exit")
    t.after(async () => {
      if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL")
      await exited
    })
    let logs = ""
    child.stdout.on("data", (chunk) => (logs += chunk))
    child.stderr.on("data", (chunk) => (logs += chunk))
    let address: string | undefined
    for (let i = 0; i < 100; i++) {
      address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(logs)?.[1]
      if (address) break
      await setTimeout(40)
    }
    assert.ok(address, logs)
    const origin = "http://localhost:3000"
    const good = await fetch(address + "/small", {
      method: "POST",
      headers: { origin, "sec-fetch-site": "cross-site" },
      body: "ok",
    })
    assert.equal(good.status, 200)
    const proxied = await fetch(address + "/small", {
      method: "OPTIONS",
      headers: { origin, "access-control-request-method": "POST", "x-forwarded-for": "127.0.0.1" },
    })
    assert.equal(proxied.status, 403)
    const slowMiddleware = await fetch(address + "/delay", { method: "POST", headers: { origin }, body: "ok" })
    assert.equal(slowMiddleware.status, 504)
    assert.equal(slowMiddleware.headers.get("access-control-allow-origin"), origin)
    for (const path of ["/small", "/stream", "/mcp"]) {
      const oversized = await new Promise<number | undefined>((resolve, reject) => {
        const request = httpRequest(
          address + path,
          { method: "POST", headers: { "transfer-encoding": "chunked" } },
          (res) => {
            res.resume()
            res.on("end", () => resolve(res.statusCode))
          },
        )
        request.on("error", reject)
        request.write("12345")
        request.end("6789")
      })
      assert.equal(oversized, 413)
    }
  },
)

test("ready probe never reports absent CORS or failed readiness", { timeout: 15000 }, async (t) => {
  const host = new URL("../src/host.ts", import.meta.url).href
  for (const [cors, fail] of [
    [false, false],
    [true, true],
  ] as const) {
    const script = `import { Effect } from "effect"; import { run } from ${JSON.stringify(host)};
      run([], { ${cors ? 'cors: { allowedOrigins: ["https://ui.example"] },' : ""}
        readiness: ${fail ? '[Effect.fail(new Error("not ready"))]' : "[]"} })`
    const child = spawn(process.execPath, ["--input-type=module", "--eval", script], {
      env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", GROOT_DEV_CORS_PROBE: "private-probe" },
      stdio: ["ignore", "pipe", "pipe"],
    })
    const exited = once(child, "exit")
    t.after(async () => {
      if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL")
      await exited
    })
    let logs = ""
    child.stdout.on("data", (chunk) => (logs += chunk))
    child.stderr.on("data", (chunk) => (logs += chunk))
    let address: string | undefined
    for (let i = 0; i < 100; i++) {
      address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(logs)?.[1]
      if (address) break
      await setTimeout(40)
    }
    assert.ok(address, logs)
    const response = await fetch(address + "/readyz", { headers: { "x-groot-dev-probe": "private-probe" } })
    assert.equal(response.status, fail ? 503 : 200)
    assert.equal(response.headers.get("x-groot-dev-origins"), null)
    child.kill("SIGTERM")
    await exited
  }
})
