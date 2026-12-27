import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { request as httpRequest } from "node:http"
import { once } from "node:events"
import test from "node:test"
import { setTimeout } from "node:timers/promises"
import { exportContracts } from "../src/host.ts"
import * as Effect from "effect/Effect"
import * as Schema from "effect/Schema"
import * as Deferred from "effect/Deferred"
import * as Fiber from "effect/Fiber"

test("hosts HTTP and MCP with a shared scope and redacted errors", { timeout: 15000 }, async (t) => {
  const hostModule = new URL("../src/host.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `
    import { Effect } from "effect"
    import { run } from ${JSON.stringify(hostModule)}
    run(Effect.gen(function* () {
      yield* Effect.acquireRelease(Effect.void, () => Effect.sync(() => console.log("released")))
      let count = 0
      return [
        { feature: "book-shop", name: "quote", http: true, mcp: true, faults: [{tag:"Invalid", code:"book.invalid", category:"invalid", message:"Invalid book", status:400},
          {tag:"Unavailable", code:"book.unavailable", category:"unavailable", message:"Book store unavailable", status:503}], declaredErrors:["book.invalid"], execute: (value) => {
          if (value === "invalid") return Effect.fail(new Error("private wrapper", { cause: { _tag: "Invalid", secret: "private business data" } }))
          if (value === "undeclared") return Effect.fail({ _tag: "Unavailable", cause: { _tag: "Invalid" }, secret: "private business data" })
          if (value === "failure") return Effect.fail("private business data")
          if (value === "defect") throw new Error("private business data")
          return Effect.sync(() => value + ":" + ++count)
        }},
        { feature: "book-shop", name: "internal", http: false, mcp: false, execute: Effect.succeed }
      ]
    }))
  `], {
    env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", GROOT_LIVE_FD: "3", GROOT_ENV: "development", NO_COLOR: "1" },
    stdio: ["ignore", "pipe", "pipe", "pipe"]
  })
  const exit = once(child, "exit")
  t.after(async () => {
    if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL")
    await exit
  })
  let live = ""
  child.stdio[3]!.on("data", chunk => { live += chunk })
  let output = ""
  child.stdout!.on("data", (chunk) => { output += chunk })
  child.stderr!.on("data", (chunk) => { output += chunk })
  let address: string | undefined
  for (let retry = 0; retry < 80; retry++) {
    address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(output)?.[1]
    if (address || child.exitCode !== null || child.signalCode !== null) break
    await setTimeout(50)
  }
  assert.ok(address, output)

  const request = (path: string, body?: unknown, headers?: Record<string, string>) => fetch(address + path, {
    ...(body === undefined ? {} : {
      method: "POST",
      body: JSON.stringify(body),
      headers: { "content-type": "application/json", ...headers }
    }),
    signal: AbortSignal.timeout(3000)
  })
  assert.deepEqual(await (await request("/healthz")).json(), { status: "ok" })
  assert.equal((await request("/v1/book-shop/quote", { value: "x" }, { "x-forwarded-for": "127.0.0.1" })).status, 401)
  assert.equal((await request("/v1/book-shop/quote", { value: "x" }, { origin: "https://outside.example" })).status, 401)

  const spec = await (await request("/openapi.json")).json()
  const exported = exportContracts([{ feature: "book-shop", name: "quote", http: true, mcp: true,
    faults: [{tag:"Invalid", code:"book.invalid", category:"invalid", message:"Invalid book", status:400}],
    declaredErrors: ["book.invalid"], execute: Effect.succeed }, { feature: "book-shop", name: "internal", http: false, mcp: false, execute: Effect.succeed }])
  assert.deepEqual(exported.openapi, spec)
  const path = "/v1/book-shop/quote"
  assert.deepEqual(Object.keys(spec.paths), [path])
  assert.equal(spec.paths[path].post.operationId, "book_shop_quote")
  const published = [{ code: "book.invalid", kind: "invalid", message: "Invalid book", status: 400 }]
  assert.deepEqual(spec.paths[path].post["x-groot-errors"], published)
  assert.equal(spec.paths[path].post.responses["503"], undefined)
  assert.equal(spec.paths[path].post.requestBody.content["application/json"].schema.properties.value.type, "string")
  assert.deepEqual(await (await request(path, { value: "http" })).json(), { result: "http:1" })
  assert.equal((await request(path, { value: 123 })).status, 400)
  const invalid = await request(path, { value: "invalid" })
  const invalidBody = await invalid.text()
  assert.equal(invalid.status, 400, invalidBody + output)
  assert.match(invalidBody, /book.invalid/)

  assert.equal((await request("/v1/book-shop/internal", { value: "hidden" })).status, 404)
  for (const value of ["failure", "defect", "undeclared"]) {
    const response = await request(path, { value })
    assert.equal(response.status, 500)
    assert.doesNotMatch(await response.text(), /private business data/)
  }

  let rpcId = 0
  const headers: Record<string, string> = { accept: "application/json, text/event-stream" }
  const rpc = (method: string, params: unknown) =>
    request("/mcp", { jsonrpc: "2.0", id: ++rpcId, method, params }, headers)
  const init = await rpc("initialize", {
    protocolVersion: "2025-11-25",
    clientInfo: { name: "groot-test", version: "1.0.0" },
    capabilities: {}
  })
  assert.equal(init.status, 200)
  const sessionId = init.headers.get("mcp-session-id")
  assert.ok(sessionId)
  headers["mcp-session-id"] = sessionId
  headers["mcp-protocol-version"] = "2025-11-25"
  assert.equal((await init.json()).result.protocolVersion, "2025-11-25")
  const initialized = await request("/mcp", { jsonrpc: "2.0", method: "notifications/initialized" }, headers)
  assert.equal(initialized.status, 202)
  const tools = await (await rpc("tools/list", {})).json()
  assert.deepEqual(exported.tools, tools.result)
  assert.deepEqual(tools.result.tools.map(({ name }: { name: string }) => name), ["book_shop_quote"])
  assert.equal(tools.result.tools[0].inputSchema.properties.value.type, "string")
  assert.deepEqual(tools.result.tools[0]._meta["groot.dev/errors"], published)
  const call = async (value: string) =>
    (await rpc("tools/call", { name: "book_shop_quote", arguments: { value } })).json()
  assert.deepEqual((await call("mcp")).result.structuredContent, { result: "mcp:2" })
  const malformedTool = await rpc("tools/call", { name: "book_shop_quote", arguments: { value: { private_field: "secret" } } })
  const malformedBody = await malformedTool.json()
  assert.deepEqual(malformedBody.result, {
    isError: true, _meta: { "groot.dev/code": "groot.invalid_request", "groot.dev/fields": [{ path: "value", message: "Invalid value" }] },
    content: [{ type: "text", text: "Invalid request" }]
  })
  const badEnvelope = await (await rpc("tools/call", { name: "book_shop_quote", arguments: [] })).json()
  assert.equal(badEnvelope.error?.code, -32602)

  const unknownTool = await (await rpc("tools/call", { name: "untrusted_private_tool", arguments: { value: "private_input" } })).json()
  assert.ok(unknownTool.error || unknownTool.result?.isError)

  const invalidTool = await call("invalid")
  assert.equal(invalidTool.result.isError, true)
  assert.match(JSON.stringify(invalidTool), /book.invalid/)
  assert.equal(invalidTool.result._meta?.["groot.dev/code"], "book.invalid")
  assert.doesNotMatch(JSON.stringify(invalidTool), /private business data/)

  for (const value of ["failure", "defect", "undeclared"]) {
    const failure = await call(value)
    assert.equal(failure.result.isError, true)
    assert.match(JSON.stringify(failure), /Internal error/)
    assert.doesNotMatch(JSON.stringify(failure), /private business data/)
  }

  child.kill("SIGTERM")
  assert.deepEqual(await exit, [0, null], output)
  assert.equal(output.match(/released/g)?.length, 1)
  assert.doesNotMatch(output, /private business data/)
  const observations = live.trim().split("\n").filter(Boolean).map(line => JSON.parse(line))
  assert.equal(observations.filter(event => event.code === "groot.invalid_request" && event.outcome === "rejected").length, 2, output + live)
  assert.equal(observations.filter(event => event.code === "book.invalid" && event.outcome === "rejected").length, 2)
  assert.ok(!live.includes("private business data"))
  assert.ok(!live.includes("untrusted_private_tool"))
  assert.ok(!live.includes("private_input"))
})

test("custom Effect schemas drive HTTP and MCP contracts and payloads", { timeout: 15000 }, async (t) => {
  const hostModule = new URL("../src/host.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `
    import { Effect, Schema } from "effect"; import { run } from ${JSON.stringify(hostModule)};
    run([{feature:"shipping",name:"estimate",http:true,mcp:true,contract:{input:Schema.Struct({units:Schema.Number}),output:Schema.Struct({total:Schema.Number}),method:"POST",path:"/custom-estimate",toolName:"estimate_custom",summary:"Estimate shipping",operationId:"estimateShipping",readOnly:true,strictInput:true,validationStatus:422},execute: input => Effect.succeed({total: input.units * 2})}, {feature:"shipping",name:"bad-output",http:true,mcp:true,contract:{input:Schema.Struct({units:Schema.Number}),toolName:"invalid_output",output:Schema.Struct({total:Schema.Int}),validationStatus:422},execute: () => Effect.succeed({total:1.5})}, {feature:"shipping",name:"lines",http:true,mcp:true,contract:{input:Schema.Struct({items:Schema.Array(Schema.Struct({price:Schema.Number}))}),output:Schema.String,validationStatus:422,strictInput:true},execute:()=>Effect.succeed("ok")}, {feature:"shipping",name:"plan",http:true,mcp:true,contract:{input:Schema.Struct({price_paise:Schema.Int,payments:Schema.Array(Schema.Number),units:Schema.Int}),output:Schema.String,validationStatus:422,strictInput:true},execute:()=>Effect.succeed("ok")}, {feature:"shipping",name:"cap",http:true,mcp:true,contract:{input:Schema.Struct(Object.fromEntries(Array.from({length:40},(_,i)=>["field"+String(39-i).padStart(2,"0"),Schema.String]))),output:Schema.String,validationStatus:422},execute:()=>Effect.succeed("ok")}, {feature:"shipping",name:"search",http:true,mcp:false,contract:{input:Schema.Struct({units:Schema.String,price_paise:Schema.String,payments:Schema.String}),output:Schema.String,method:"GET",validationStatus:422},execute:()=>Effect.succeed("ok")}], { limits: { bodyBytes: 512 } })
  `], { env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", GROOT_LIVE_FD: "3", GROOT_ENV: "development", NO_COLOR: "1" }, stdio: ["ignore", "pipe", "pipe", "pipe"] })
  const exit = once(child, "exit")
  t.after(async () => { if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL"); await exit })
  let output = ""; child.stdout!.on("data", chunk => { output += chunk }); child.stderr!.on("data", chunk => { output += chunk })
  let live = ""; child.stdio[3]!.on("data", chunk => { live += chunk })
  let address: string | undefined
  for (let i = 0; i < 80; i++) { address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(output)?.[1]; if (address) break; await setTimeout(50) }
  assert.ok(address, output)
  const response = await fetch(address + "/custom-estimate", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ units: 3 }) })
  assert.deepEqual(await response.json(), { total: 6 })
  const invalid = await fetch(address + "/custom-estimate", { method:"POST", headers:{"content-type":"application/json"}, body:JSON.stringify({units:3, extra:true}) }); assert.equal(invalid.status,422)
  const invalidBody = { code: "groot.invalid_request", message: "Invalid request" }
  for (const [body, contentType, status] of [
    ["", "application/json", 400],
    ["{", "application/json", 400],
    [JSON.stringify({ units: "wrong" }), "application/json", 422],
    [JSON.stringify({ units: 3 }), "text/plain", 415],
  ] as const) {
    const rejected: Response = await fetch(address + "/custom-estimate", { method: "POST", headers: { "content-type": contentType }, body })
    assert.equal(rejected.status, status)
    assert.deepEqual(await rejected.json(), body.includes("wrong") ? { ...invalidBody, fields: [{ path: "units", message: "Invalid value" }] } : invalidBody)
  }
  const nested = await fetch(address + "/v1/shipping/lines", {method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({items:[{price:"private value"}]})})
  assert.deepEqual(await nested.json(), { ...invalidBody, fields:[{path:"items[0].price",message:"Invalid value"}] })
  const unknown = await fetch(address + "/v1/shipping/lines", {method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({items:[], private_key:"secret"})})
  assert.doesNotMatch(JSON.stringify(await unknown.json()), /private_key|secret/)
  const missingFields = [{path:"payments",message:"Invalid value"},{path:"price_paise",message:"Invalid value"}]
  const missing = await fetch(address + "/v1/shipping/plan", {method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({units:12})})
  assert.equal(missing.status,422)
  assert.deepEqual(await missing.json(), {...invalidBody,fields:missingFields})
  const missingQuery = await fetch(address + "/v1/shipping/search?units=12")
  assert.equal(missingQuery.status,422)
  assert.deepEqual(await missingQuery.json(), {...invalidBody,fields:missingFields})
  const inexactFields = [...missingFields,{path:"units",message:"Invalid value"}]
  const inexact = await fetch(address + "/v1/shipping/plan", {method:"POST",headers:{"content-type":"application/json"},body:'{"units":12.00000000000000001}'})
  assert.equal(inexact.status,422)
  assert.deepEqual(await inexact.json(), {...invalidBody,fields:inexactFields})
  const badValues = {units:"private units",price_paise:"private price",payments:["private amount"],private_key:"secret"}
  const badFields = [{path:"payments[0]",message:"Invalid value"},{path:"price_paise",message:"Invalid value"},{path:"units",message:"Invalid value"}]
  const several = await fetch(address + "/v1/shipping/plan", {method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify(badValues)})
  assert.deepEqual(await several.json(),{...invalidBody,fields:badFields})
  const cappedFields = Array.from({length:32},(_,i)=>({path:"field"+String(i).padStart(2,"0"),message:"Invalid value"}))
  const capped = await fetch(address + "/v1/shipping/cap", {method:"POST",headers:{"content-type":"application/json"},body:"{}"})
  assert.deepEqual(await capped.json(),{...invalidBody,fields:cappedFields})
  for (const contentType of ["Application/JSON; charset=utf-8", "application/vnd.books+json; charset=utf-8"]) {
    const accepted: Response = await fetch(address + "/custom-estimate", { method: "POST", headers: { "content-type": contentType }, body: JSON.stringify({ units: 3 }) })
    assert.equal(accepted.status, 200)
    assert.deepEqual(await accepted.json(), { total: 6 })
  }
  const noContentType = await fetch(address + "/custom-estimate", { method: "POST", body: new TextEncoder().encode(JSON.stringify({ units: 3 })) })
  assert.equal(noContentType.status, 200)
  const oversized = await new Promise<{ status: number | undefined; body: string }>((resolve, reject) => {
    const request = httpRequest(address + "/custom-estimate", { method: "POST", headers: { "content-type": "application/json", "transfer-encoding": "chunked" } }, response => {
      let body = ""
      response.setEncoding("utf8").on("data", chunk => { body += chunk }).on("end", () => resolve({ status: response.statusCode, body }))
    })
    request.on("error", reject)
    request.write(" ".repeat(600))
    request.end()
  })
  assert.equal(oversized.status, 413)
  assert.deepEqual(JSON.parse(oversized.body), { code: "groot.invalid_request", message: "Request body too large" })
  const badOutput: Response = await fetch(address + "/v1/shipping/bad-output", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ units: 3 }) })
  assert.equal(badOutput.status, 500)
  assert.deepEqual(await badOutput.json(), { code: "groot.internal", message: "Internal error" })
  const openapi = await (await fetch(address + "/openapi.json")).json() as {paths: Record<string, unknown>}
  assert.ok(openapi.paths["/custom-estimate"])
  const post = (openapi.paths["/custom-estimate"] as {post:{operationId:string;responses:Record<string,unknown>}}).post
  assert.equal(post.operationId,"estimateShipping"); for (const status of ["400", "413", "415", "422"]) assert.ok(post.responses[status])
  assert.ok((post.responses["422"] as any).content["application/json"].schema.properties.fields)
  const init = await fetch(address + "/mcp", { method: "POST", headers: {"content-type": "application/json", accept: "application/json, text/event-stream"}, body: JSON.stringify({jsonrpc:"2.0", id:1, method:"initialize", params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}}) })
  const session = init.headers.get("mcp-session-id"); assert.ok(session)
  const headers = { "content-type": "application/json", accept: "application/json, text/event-stream", "mcp-session-id": session, "mcp-protocol-version": "2025-11-25" }
  await fetch(address + "/mcp", {method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",method:"notifications/initialized"})})
  const tools = await (await fetch(address + "/mcp", {method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",id:2,method:"tools/list",params:{}})})).json() as {result:{tools:{name:string;annotations:{readOnlyHint:boolean}}[]}}
  assert.equal(tools.result.tools.find(tool => tool.name === "estimate_custom")?.annotations.readOnlyHint, true)
  const result = await (await fetch(address + "/mcp", {method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"estimate_custom",arguments:{units:4}}})})).json() as {result:{structuredContent:unknown}}
  assert.deepEqual(result.result.structuredContent, {total:8})
  const invalidTool = await (await fetch(address + "/mcp", { method: "POST", headers, body: JSON.stringify({ jsonrpc:"2.0", id: 5, method:"tools/call", params: { name:"estimate_custom", arguments: { units:"private input" } } }) })).json()
  assert.deepEqual(invalidTool.result?._meta?.["groot.dev/fields"], [{ path: "units", message: "Invalid value" }])
  assert.doesNotMatch(JSON.stringify(invalidTool), /private input/)
  const missingTool = await (await fetch(address + "/mcp", {method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",id:6,method:"tools/call",params:{name:"shipping_plan",arguments:{units:12}}})})).json()
  assert.deepEqual(missingTool.result?._meta?.["groot.dev/fields"],missingFields)
  const inexactTool = await (await fetch(address + "/mcp", {method:"POST",headers,body:'{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"shipping_plan","arguments":{"units":12.00000000000000001}}}'})).json()
  assert.deepEqual(inexactTool.result?._meta?.["groot.dev/fields"],inexactFields)
  const severalTool = await (await fetch(address + "/mcp", {method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",id:8,method:"tools/call",params:{name:"shipping_plan",arguments:badValues}})})).json()
  assert.deepEqual(severalTool.result?._meta?.["groot.dev/fields"],badFields)
  assert.doesNotMatch(JSON.stringify(severalTool),/private|secret/)
  const cappedTool = await (await fetch(address + "/mcp", {method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",id:9,method:"tools/call",params:{name:"shipping_cap",arguments:{}}})})).json()
  assert.deepEqual(cappedTool.result?._meta?.["groot.dev/fields"],cappedFields)
  const badTool = await (await fetch(address + "/mcp", {
    method: "POST", headers,
    body: JSON.stringify({ jsonrpc: "2.0", id: 4, method: "tools/call", params: { name: "invalid_output", arguments: { units: 4 } } }),
  })).json()
  assert.equal(badTool.result?.isError, true, JSON.stringify(badTool))
  assert.equal(badTool.result?._meta?.["groot.dev/code"], "groot.tool_failed")
  assert.doesNotMatch(JSON.stringify(badTool), /1\.5|SchemaError/)

  child.kill("SIGTERM")
  await exit
  const events = live.trim().split("\n").filter(Boolean).map(line => JSON.parse(line))
  assert.equal(events.filter(event => event.transport === "http" && event.code === "groot.invalid_request").length, 13)
  assert.deepEqual(events.filter(event => event.operation === "operation:shipping/bad-output")
    .map(event => [event.transport, event.outcome, event.code]), [
      ["http", "failed", "groot.internal"], ["mcp", "failed", "groot.tool_failed"],
    ])
})

test("readiness, admission limits and a scoped custom transport share one host", { timeout: 15000 }, async (t) => {
  const hostModule = new URL("../src/host.ts", import.meta.url).href
  const transportModule = new URL("../src/transports.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `
    import { Effect, Layer } from "effect"; import { HttpRouter, HttpServerResponse } from "effect/http";
    import { run } from ${JSON.stringify(hostModule)}; import { Custom } from ${JSON.stringify(transportModule)};
    const extra = Layer.mergeAll(HttpRouter.add("GET", "/extra", HttpServerResponse.text("custom")), Layer.effectDiscard(Effect.acquireRelease(Effect.void, () => Effect.sync(() => console.log("custom-released")))));
    run([{feature:"shipping",name:"slow",http:true,mcp:false,execute: () => Effect.andThen(Effect.sleep(300), Effect.succeed("done"))}], {custom:[Custom.transport("events", extra)], readiness:[Effect.fail("private-ready-diagnostic")], limits:{bodyBytes:100,requestTimeoutMs:30,drainTimeoutMs:1000}})
  `], { env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", NO_COLOR: "1" }, stdio: ["ignore", "pipe", "pipe"] })
  const exit = once(child, "exit")
  t.after(async () => { if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL"); await exit })
  let output = ""; child.stdout!.on("data", chunk => { output += chunk }); child.stderr!.on("data", chunk => { output += chunk })
  let address: string | undefined
  for (let i = 0; i < 80; i++) { address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(output)?.[1]; if (address) break; await setTimeout(50) }
  assert.ok(address, output)
  assert.equal(await (await fetch(address + "/extra")).text(), "custom")
  const ready = await fetch(address + "/readyz"); assert.equal(ready.status, 503); assert.doesNotMatch(await ready.text(), /private-ready/)
  const oversized = await fetch(address + "/v1/shipping/slow", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ value: "x".repeat(200) }) }); assert.equal(oversized.status, 413)
  const slow = await fetch(address + "/v1/shipping/slow", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ value: "x" }) }); assert.equal(slow.status, 504)
  child.kill("SIGTERM"); assert.deepEqual(await exit, [0, null]); assert.match(output, /custom-released/)
})

test("shutdown drains an active operation before releasing its scope", { timeout: 15000 }, async t => {
  const hostModule = new URL("../src/host.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `import { Effect } from "effect"; import { run } from ${JSON.stringify(hostModule)}; run([{feature:"shipping",name:"write",http:true,mcp:false,execute: value => Effect.gen(function*(){ console.log("write-started"); yield* Effect.sleep(400); return value })}], {limits:{drainTimeoutMs:2000}})`], {env:{...process.env,GROOT_ADDR:"127.0.0.1:0",NO_COLOR:"1"},stdio:["ignore","pipe","pipe"]})
  const exit = once(child, "exit"); t.after(async () => { if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL"); await exit })
  let output = ""; child.stdout.on("data", chunk => output += chunk); child.stderr.on("data", chunk => output += chunk)
  let address: string | undefined
  for (let i = 0; i < 80; i++) { address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(output)?.[1]; if (address) break; await setTimeout(50) }
  assert.ok(address, output)
  const response = fetch(address + "/v1/shipping/write", {method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({value:"saved"})})
  for (let i = 0; i < 80 && !output.includes("write-started"); i++) await setTimeout(25)
  assert.match(output, /write-started/); child.kill("SIGTERM")
  assert.deepEqual(await (await response).json(), {result:"saved"})
  assert.deepEqual(await exit, [0, null], output)
})

test("shutdown bounds draining of an operation that never completes", { timeout: 10000 }, async t => {
  const host = new URL("../src/host.ts", import.meta.url).href
  const child = spawn(process.execPath,["--input-type=module","--eval",`import { Effect } from "effect"; import { run } from ${JSON.stringify(host)}; run([{feature:"shipping",name:"slow",http:true,mcp:false,execute:()=>Effect.andThen(Effect.sync(()=>console.log("started")),Effect.never)}], {limits:{drainTimeoutMs:150,requestTimeoutMs:30000}})`],{env:{...process.env,GROOT_ADDR:"127.0.0.1:0"},stdio:["ignore","pipe","pipe"]})
  const exit=once(child,"exit"); t.after(async()=>{if(child.exitCode===null && child.signalCode===null) child.kill("SIGKILL"); await exit})
  let logs=""; child.stdout.on("data",chunk=>logs+=chunk); child.stderr.on("data",chunk=>logs+=chunk); let address:string|undefined
  for(let i=0;i<80;i++){address=/Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(logs)?.[1];if(address)break;await setTimeout(50)} assert.ok(address,logs)
  const request=fetch(address+"/v1/shipping/slow",{method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({value:"x"})}).catch(()=>undefined)
  for(let i=0;i<80&&!logs.includes("started");i++)await setTimeout(25); assert.match(logs,/started/)
  const start=Date.now(); child.kill("SIGTERM"); assert.deepEqual(await exit,[0,null],logs); assert.ok(Date.now()-start<2000,logs); await request
})


test("interrupted shutdown waiters unregister after each completed request", async () => {
  const shutdown = Deferred.makeUnsafe<void>()
  await Effect.runPromise(Effect.gen(function* () {
    for (let i = 0; i < 1000; i++) {
      const waiter = yield* Effect.forkChild(Deferred.await(shutdown))
      yield* Effect.yieldNow
      assert.equal(shutdown.resumes?.length, 1)
      yield* Fiber.interrupt(waiter)
      assert.equal(shutdown.resumes?.length ?? 0, 0)
    }
  }))
  assert.equal(Deferred.doneUnsafe(shutdown, Effect.void), true)
  await Effect.runPromise(Deferred.await(shutdown))
})

test("public HTTP faults serialize safe bodies without internal tags", { timeout: 15000 }, async t => {
 const host = new URL("../src/host.ts", import.meta.url).href
 const child=spawn(process.execPath,["--input-type=module","--eval",`import { Effect } from "effect"; import { run } from ${JSON.stringify(host)}; run([{feature:"shipping",name:"quote",http:true,mcp:true,faults:[{tag:"Invalid",code:"shipping.invalid",category:"invalid",message:"Invalid input",status:400},{tag:"Unavailable",code:"shipping.unavailable",category:"unavailable",message:"Temporarily unavailable",status:503},{tag:"Limit",code:"shipping.limit",category:"conflict",message:"Limit reached",status:409,details:{limit:"integer"}},{tag:"Missing",code:"shipping.missing",category:"not_found",message:"Not found",status:404},{tag:"Condition",code:"shipping.condition",category:"precondition_failed",message:"Precondition failed",status:412}],declaredErrors:["shipping.invalid","shipping.unavailable","shipping.limit","shipping.missing","shipping.condition"],execute:value=>Effect.fail(value==="invalid"?{_tag:"Invalid",detail:"private"}:value==="unavailable"?{_tag:"Unavailable",detail:"private"}:value==="limit"?{_tag:"Limit",details:{limit:4},secret:"private"}:value==="limit-missing"?{_tag:"Limit",secret:"private"}:value==="missing"?{_tag:"Missing"}:value==="condition"?{_tag:"Condition"}:new Error("private"))}])`],{env:{...process.env,GROOT_ADDR:"127.0.0.1:0"},stdio:["ignore","pipe","pipe"]})
 const exit=once(child,"exit");t.after(async()=>{if(child.exitCode===null&&child.signalCode===null)child.kill("SIGKILL");await exit})
 let logs="";child.stdout.on("data",chunk=>logs+=chunk);child.stderr.on("data",chunk=>logs+=chunk);let address:string|undefined
 for(let i=0;i<80;i++){address=/Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(logs)?.[1];if(address)break;await setTimeout(50)}assert.ok(address,logs)
 for(const [value,status,code,message] of [["invalid",400,"shipping.invalid","Invalid input"],["unavailable",503,"shipping.unavailable","Temporarily unavailable"],["missing",404,"shipping.missing","Not found"],["condition",412,"shipping.condition","Precondition failed"],["unexpected",500,"groot.internal","Internal error"]] as const){
  const response: Response=await fetch(address+"/v1/shipping/quote",{method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({value})});assert.equal(response.status,status);assert.deepEqual(await response.json(),{code,message})
 }
 const limited = await fetch(address+"/v1/shipping/quote",{method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({value:"limit"})})
 assert.equal(limited.status,409); assert.deepEqual(await limited.json(),{code:"shipping.limit",message:"Limit reached",details:{limit:4}})
 const noDetails = await fetch(address+"/v1/shipping/quote",{method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({value:"limit-missing"})})
 assert.equal(noDetails.status,500); assert.deepEqual(await noDetails.json(),{code:"groot.internal",message:"Internal error"})
 const init = await fetch(address+"/mcp",{method:"POST",headers:{"content-type":"application/json",accept:"application/json, text/event-stream"},body:JSON.stringify({jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}})})
 const session = init.headers.get("mcp-session-id"); assert.ok(session)
 const headers = {"content-type":"application/json",accept:"application/json, text/event-stream","mcp-session-id":session,"mcp-protocol-version":"2025-11-25"}
 await fetch(address+"/mcp",{method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",method:"notifications/initialized"})})
 const mcp = await (await fetch(address+"/mcp",{method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",id:2,method:"tools/call",params:{name:"shipping_quote",arguments:{value:"limit"}}})})).json()
 assert.equal(mcp.result?._meta?.["groot.dev/code"],"shipping.limit")
 assert.deepEqual(mcp.result?._meta?.["groot.dev/details"],{limit:4})
 assert.doesNotMatch(JSON.stringify(mcp),/private/)
 const spec=await (await fetch(address+"/openapi.json")).json(); const responses=spec.paths["/v1/shipping/quote"].post.responses
 assert.ok(responses["409"])
 const limitSchema = responses["409"].content["application/json"].schema
 const limitVariant = limitSchema.oneOf.find((entry: any) => entry.properties?.code?.const === "shipping.limit")
 assert.deepEqual(limitVariant.required,["code","message","details"])
 assert.deepEqual(limitVariant.properties.details,{type:"object",additionalProperties:false,required:["limit"],properties:{limit:{type:"integer"}}})
 assert.deepEqual(limitSchema.oneOf[0].allOf[1].not.properties.code.enum,["shipping.limit"])
 assert.deepEqual(spec.paths["/v1/shipping/quote"].post["x-groot-errors"].find((e: {code:string}) => e.code === "shipping.limit").details, {limit:"integer"})
 for(const status of ["400","404","409","412","503","500"]) assert.doesNotMatch(JSON.stringify(responses[status]),/_tag/)
 child.kill("SIGTERM");assert.deepEqual(await exit,[0,null],logs)
})

test("OpenAPI describes validation fields and declared details for default and 422 responses", () => {
 const input = Schema.Struct({ units: Schema.Number }), output = Schema.String
 const operations = [
  { feature:"shop", name:"plain", http:true, mcp:false, contract:{input,output}, execute:Effect.succeed },
  { feature:"shop", name:"fault", http:true, mcp:false, contract:{input,output}, execute:Effect.succeed,
    faults:[{tag:"Invalid",code:"shop.invalid",category:"invalid" as const,status:400 as const,message:"Invalid",details:{limit:"integer" as const}}], declaredErrors:["shop.invalid"] },
  { feature:"shop", name:"typed", http:true, mcp:false, contract:{input,output,validationStatus:422 as const}, execute:Effect.succeed },
 ]
 const doc = exportContracts(operations).openapi as any
 for (const [name,status] of [["plain","400"],["fault","400"],["typed","422"]] as const) {
  const schema = doc.paths[`/v1/shop/${name}`].post.responses[status].content["application/json"].schema
  const base = name === "fault" ? schema.oneOf[0].allOf[0] : schema
  assert.ok(base.properties.fields)
  assert.ok(base.properties.details)
 }
})


test("OpenAPI distinguishes detailed codes sharing 400, 409 and 503 responses", () => {
 const errors = [
  {tag:"Invalid",code:"shop.invalid",category:"invalid" as const,status:400 as const,message:"Invalid",details:{field:"string" as const}},
  {tag:"Limit",code:"shop.limit",category:"conflict" as const,status:409 as const,message:"Limit",details:{limit:"integer" as const, enabled:"boolean" as const}},
  {tag:"Other",code:"shop.other",category:"conflict" as const,status:409 as const,message:"Other",details:{ratio:"number" as const}},
  {tag:"Plain",code:"shop.plain",category:"conflict" as const,status:409 as const,message:"Plain"},
  {tag:"Offline",code:"shop.offline",category:"unavailable" as const,status:503 as const,message:"Offline",details:{region:"string" as const}},
 ]
 const operation = {feature:"shop",name:"quote",http:true,mcp:false,execute:Effect.succeed,faults:errors,declaredErrors:errors.map(error=>error.code)}
 const route = (exportContracts([operation],true).openapi as any).paths["/v1/shop/quote"].post
 for (const status of ["400","409","503"]) {
  const schema=route.responses[status].content["application/json"].schema
  const typed=errors.filter(entry=>String(entry.status)===status && "details" in entry)
  assert.equal(schema.oneOf.length,typed.length+1)
  assert.deepEqual(new Set(schema.oneOf[0].allOf[1].not.properties.code.enum),new Set(typed.map(entry=>entry.code)))
  for (const error of typed) {
   const variant=schema.oneOf.find((value:any)=>value.properties?.code?.const===error.code)
   assert.deepEqual(variant.required,["code","message","details"])
   assert.equal(variant.additionalProperties,false)
   assert.equal(variant.properties.details.additionalProperties,false)
   assert.deepEqual(variant.properties.details.required,Object.keys(error.details!).sort())
   for(const [key,type] of Object.entries(error.details!)) assert.equal(variant.properties.details.properties[key].type,type)
  }
 }
 assert.ok(route.responses["400"].content["application/json"].schema.oneOf[0].allOf[0].properties.fields)
 assert.ok(route.responses["503"].content["application/json"].schema.oneOf[0].allOf[0])
 assert.equal(route["x-groot-errors"].length,5)
})
