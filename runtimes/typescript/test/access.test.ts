import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { once } from "node:events"
import { setTimeout } from "node:timers/promises"
import { test } from "node:test"
import { Effect, Schema } from "effect"
import { exportContracts } from "../src/host.ts"
import { SessionOwners, sessionOwner } from "../src/mcp-sessions.ts"

test("ambiguous transport registrations fail before an HTTP guard or MCP tool can be replaced", () => {
  const first = {feature:"billing", name:"pay-invoice", http:true, mcp:false, execute:() => Effect.succeed("ok")}
  const other = {...first, feature:"billing-pay", name:"invoice"}
  const schema = {input:Schema.Struct({}), output:Schema.String}
  assert.throws(() => exportContracts([first, {...other, contract:{...schema, operationId:"custom"}}], true), /duplicate operation/)
  assert.throws(() => exportContracts([first, {...other, name:"other", contract:{...schema, operationId:"billing_pay_invoice"}}]), /duplicate operation/)
  assert.throws(() => exportContracts([first, {...other, name:"other", contract:{...schema, path:"/v1/billing/pay-invoice"}}]), /duplicate operation/)
  assert.throws(() => exportContracts([{...first, http:false, mcp:true}, {...other, http:false, mcp:true}]), /duplicate operation/)
  assert.doesNotThrow(() => exportContracts([first, {...first, http:false, mcp:true}]))
})

test("MCP bindings are specific to the actor, workspace and bound session and expire on idle", () => {
  const actor = { subject: "reader", workspace: "north" }
  const owner = sessionOwner(actor, "session-a")
  const sessions = new SessionOwners(2, 100)
  sessions.remember("a", owner, 0)
  assert.equal(sessions.accepts("a", sessionOwner({ ...actor, workspace: "south" }, "session-a"), 10), false)
  assert.equal(sessions.accepts("a", sessionOwner(actor, "session-b"), 20), false)
  assert.equal(sessions.accepts("a", owner, 100), false, "unsuccessful checks cannot extend a session")
  sessions.remember("b", owner, 200)
  sessions.remember("c", owner, 201)
  assert.ok(sessions.accepts("b", owner, 250))
  sessions.remember("d", owner, 255)
  assert.equal(sessions.accepts("c", owner, 260), false)
  assert.ok(sessions.accepts("b", owner, 305))
  sessions.forget("b")
  assert.equal(sessions.accepts("b", owner, 306), false)
})

test("policy authenticates HTTP and filters MCP discovery without leaking errors", { timeout: 15000 }, async t => {
  const host = new URL("../src/host.ts", import.meta.url).href, access = new URL("../src/access.ts", import.meta.url).href, transports = new URL("../src/transports.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `
    import { Effect, Option } from "effect"; import { HttpServerResponse } from "effect/http"; import { run } from ${JSON.stringify(host)}; import { Unauthenticated, Current } from ${JSON.stringify(access)}; import { Custom } from ${JSON.stringify(transports)};
    const access = { authenticate: c => c.bearer === "outage" ? Effect.fail(new Error("private-auth-diagnostic")) : ["reader","editor"].includes(c.bearer) ? Effect.succeed({subject:c.bearer,workspace:"verified"}) : Effect.fail(new Unauthenticated()), authorize: (p,id) => Effect.succeed(id !== "operation:shipping/tax" || p.subject === "editor") };
    run([{feature:"shipping",name:"quote",http:true,mcp:true,execute:() => Effect.map(Effect.serviceOption(Current), p => Option.isSome(p) ? p.value.subject + ":" + p.value.workspace : "missing")},{feature:"shipping",name:"compare",http:true,mcp:true,dependencies:["operation:shipping/quote","operation:shipping/tax"],execute:Effect.succeed}], {access, custom:[Custom.authorized("events", [{method:"GET",path:"/custom",operation:"operation:shipping/tax",handler:Effect.succeed(HttpServerResponse.text("allowed"))}])]});
  `], { env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", NO_COLOR: "1", GROOT_LIVE_FD: "3", GROOT_ENV: "development" }, stdio: ["ignore", "pipe", "pipe", "pipe"] })
  const exit = once(child, "exit"); t.after(async () => { if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL"); await exit })
  let output = "", events = ""; child.stdout!.on("data", chunk => { output += chunk }); child.stderr!.on("data", chunk => { output += chunk }); child.stdio[3]!.on("data", chunk => { events += chunk })
  let address: string | undefined
  for (let i = 0; i < 80; i++) { address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(output)?.[1]; if (address) break; await setTimeout(50) }
  assert.ok(address, output)
  const request = (route: string, token = "", payload: unknown = {value:"x"}, headers: Record<string,string> = {}) => fetch(address + route, { method: "POST", headers: { "content-type":"application/json", ...(token ? {authorization:`Bearer ${token}`} : {}), ...headers }, body: JSON.stringify(payload) })
  assert.equal((await fetch(address + "/healthz")).status, 200)
  assert.equal((await fetch(address + "/readyz")).status, 200)
  assert.equal((await fetch(address + "/openapi.json", { headers: { authorization: "Bearer reader" } })).status, 404)
  assert.notEqual((await request("/healthz")).status, 200)
  assert.notEqual((await request("/readyz")).status, 200)
  const missing = await request("/v1/shipping/quote")
  assert.equal(missing.status, 401)
  assert.equal(missing.headers.get("www-authenticate"), "Bearer")
  assert.equal((await request("/v1/shipping/quote", "outage")).status, 503)
  const quote = await request("/v1/shipping/quote", "reader"); assert.equal(quote.status, 200); assert.deepEqual(await quote.json(), {result:"reader:verified"})
  assert.equal((await request("/v1/shipping/compare", "reader")).status, 403)
  assert.equal((await request("/v1/shipping/compare", "editor")).status, 200)
  assert.equal((await fetch(address + "/custom", {headers:{authorization:"Bearer reader"}})).status, 403)
  assert.equal((await fetch(address + "/custom", {headers:{authorization:"Bearer editor"}})).status, 200)

  const headers: Record<string,string> = { accept:"application/json, text/event-stream" }
  const init = await request("/mcp", "reader", {jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}}, headers)
  const session = init.headers.get("mcp-session-id"); assert.ok(session)
  headers["mcp-session-id"] = session; headers["mcp-protocol-version"] = "2025-11-25"
  await request("/mcp", "reader", {jsonrpc:"2.0",method:"notifications/initialized"}, headers)
  for (const [method, params] of [["tools/list", {}], ["tools/call", {name:"shipping_quote",arguments:{value:"x"}}]]) {
    const wrongOwner = await request("/mcp", "editor", { jsonrpc: "2.0", id: 12, method, params }, headers)
    assert.equal(wrongOwner.status, 404)
    assert.doesNotMatch(await wrongOwner.text(), /reader|editor|shipping_quote/)
  }
  const list = await (await request("/mcp", "reader", {jsonrpc:"2.0",id:2,method:"tools/list",params:{}}, headers)).json() as {result:{tools:{name:string}[]}}
  assert.deepEqual(list.result.tools.map(tool => tool.name), ["shipping_quote"])
  const permitted = await (await request("/mcp", "reader", {jsonrpc:"2.0",id:4,method:"tools/call",params:{name:"shipping_quote",arguments:{value:"x"}}}, headers)).json() as {result:{structuredContent:{result:string}}}
  assert.equal(permitted.result.structuredContent.result, "reader:verified")
  const denied = await (await request("/mcp", "reader", {jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"shipping_compare",arguments:{value:"x"}}}, headers)).json() as {result?:{isError?:boolean};error?:unknown}
  assert.equal(denied.result?.isError, true, JSON.stringify(denied))
  const callWithBadArguments = async (name: string, id: number) => (await request("/mcp", "reader", {
    jsonrpc: "2.0", id, method: "tools/call", params: { name, arguments: { value: { private_field: "secret" } } },
  }, headers)).json()
  const deniedBadInput = await callWithBadArguments("shipping_compare", 5)
  const permittedBadInput = await callWithBadArguments("shipping_quote", 6)
  assert.deepEqual(deniedBadInput.result, denied.result, "denied callers must not receive validation feedback")
  assert.equal(permittedBadInput.result?._meta?.["groot.dev/code"], "groot.invalid_request")
  assert.doesNotMatch(JSON.stringify([deniedBadInput, permittedBadInput]), /private_field|secret/)

  child.kill("SIGTERM"); assert.deepEqual(await exit, [0, null])
  const recorded = events.trim().split("\n").filter(Boolean).map(line => JSON.parse(line))
  const deniedEvents = recorded.filter(event => event.code === "groot.forbidden")
  assert.deepEqual(deniedEvents.map(event => event.transport).sort(), ["http", "mcp", "mcp"], events)
  assert.equal(recorded.filter(event => event.transport === "mcp" && event.code === "groot.invalid_request").length, 1, events)
  assert.doesNotMatch(events, /private_field|secret/)
  assert.doesNotMatch(output + events, /private-auth-diagnostic/)
})


test("authentication occupies admission slot and is covered by deadline", { timeout: 15000 }, async t => {
  const host = new URL("../src/host.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `import { Effect } from "effect"; import { run } from ${JSON.stringify(host)}; const access = { authenticate: c => c.bearer === "slow" ? Effect.andThen(Effect.sync(() => console.log("auth-started")), Effect.never) : Effect.succeed({subject:"ok",workspace:""}), authorize: () => Effect.succeed(true) }; run([{feature:"shipping",name:"quote",http:true,mcp:false,execute:Effect.succeed}], {access,limits:{concurrent:1,requestTimeoutMs:500}})`], {env:{...process.env,GROOT_ADDR:"127.0.0.1:0",NO_COLOR:"1"},stdio:["ignore","pipe","pipe"]})
  const exit = once(child,"exit"); t.after(async()=>{if(child.exitCode===null && child.signalCode===null) child.kill("SIGKILL"); await exit})
  let logs=""; child.stdout.on("data",chunk=>logs+=chunk); child.stderr.on("data",chunk=>logs+=chunk)
  let address: string | undefined; for(let i=0;i<80;i++){address=/Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(logs)?.[1]; if(address)break; await setTimeout(50)} assert.ok(address,logs)
  const request = (token:string) => fetch(address + "/v1/shipping/quote",{method:"POST",headers:{"content-type":"application/json",authorization:`Bearer ${token}`},body:JSON.stringify({value:"x"})})
  const slow=request("slow"); for(let i=0;i<80&&!logs.includes("auth-started");i++) await setTimeout(10); assert.match(logs,/auth-started/)
  assert.equal((await request("ok")).status,429); assert.equal((await slow).status,504); assert.equal((await request("ok")).status,200)
  child.kill("SIGTERM"); assert.deepEqual(await exit,[0,null],logs)
})

test("wildcard listener and reserved management routes fail before acquisition", { timeout: 15000 }, async () => {
  const host = new URL("../src/host.ts", import.meta.url).href, transports = new URL("../src/transports.ts", import.meta.url).href
  const { spawnSync } = await import("node:child_process")
  const scripts = [
    { addr:":0", code:`run([])` },
    { addr:"127.0.0.1:0", code:`run([], {custom:[Custom.authorized("custom",[{method:"POST",path:"/healthz",operation:"operation:shipping/quote",handler:Effect.succeed(HttpServerResponse.text("bad"))}])]})` },
    { addr:"127.0.0.1:0", code:`run([{feature:"shipping",name:"quote",http:true,mcp:false,contract:{input:Schema.String,output:Schema.String,path:"/readyz"},execute:Effect.succeed}])` },
  ]
  for (const item of scripts) {
    const result=spawnSync(process.execPath,["--input-type=module","--eval",`import { Effect, Schema } from "effect"; import { HttpServerResponse } from "effect/http"; import { run } from ${JSON.stringify(host)}; import { Custom } from ${JSON.stringify(transports)}; ${item.code}`],{env:{...process.env,GROOT_ADDR:item.addr},encoding:"utf8",timeout:5000})
    assert.notEqual(result.status,0); assert.match(result.stderr+result.stdout,/non-loopback listener|reserved management path/)
  }
})

test("contract exports distinguish public and protected operations and cookie alternatives", () => {
  const operations = ["public", "private"].map(name => ({ feature: "billing", name, http: true, mcp: true, execute: Effect.succeed }))
  const result = exportContracts(operations, true, "Billing", { publicOperations: ["operation:billing/public"], sessionCookieName: "sid", mcpResource: "https://example.org/mcp" })
  const document = result.openapi as any
  const publicHttp = document.paths["/v1/billing/public"].post
  const privateHttp = document.paths["/v1/billing/private"].post
  assert.deepEqual(publicHttp.security, [])
  assert.deepEqual(publicHttp["x-groot-access"], {scheme:"none",authorization:"public",discovery:"public"})
  assert.equal(publicHttp.responses["401"], undefined)
  assert.ok(privateHttp.responses["401"])
  assert.deepEqual(privateHttp.security, [{GrootBearer:[]},{GrootSession:[]}])
  assert.deepEqual(document.security, [{GrootBearer:[]},{GrootSession:[]}])
  assert.deepEqual(document.components.securitySchemes.GrootSession, {type:"apiKey",in:"cookie",name:"sid"})
  const pub = result.tools.tools.find(tool => tool.name === "billing_public")!._meta?.["groot.dev/access"]
  const priv = result.tools.tools.find(tool => tool.name === "billing_private")!._meta?.["groot.dev/access"]
  assert.deepEqual(pub, {scheme:"none",authorization:"public",discovery:"public"})
  assert.deepEqual(priv, {scheme:"bearer",authorization:"operation",discovery:"authorized",resourceMetadata:"https://example.org/.well-known/oauth-protected-resource/mcp"})
  const mixed = {feature:"shop",name:"mixed",http:true,mcp:true,dependencies:["operation:shop/priv"],execute:Effect.succeed}
  const mixedResult = exportContracts([mixed],true,"app",{publicOperations:["operation:shop/mixed"],sessionCookieName:"sid"})
  assert.deepEqual((mixedResult.openapi as any).paths["/v1/shop/mixed"].post.security,[{GrootBearer:[]},{GrootSession:[]}])
  assert.equal((mixedResult.tools.tools[0]?._meta?.["groot.dev/access"] as any).scheme,"bearer")
  const split = exportContracts([{...mixed,mcp:false,dependencies:[]},{...mixed,http:false}],true,"app",{publicOperations:["operation:shop/mixed"]})
  assert.deepEqual((split.openapi as any).paths["/v1/shop/mixed"].post.security,[])
  assert.equal((split.tools.tools[0]?._meta?.["groot.dev/access"] as any).scheme,"bearer")

})

test("live MCP advertises public grants only when every dependency is public", {timeout:15000}, async t => {
  const host = new URL("../src/host.ts", import.meta.url).href, access = new URL("../src/access.ts", import.meta.url).href
  const script = `import {Effect} from "effect"; import {run} from ${JSON.stringify(host)}; import {heimdallWithBackend} from ${JSON.stringify(access)};
  const policy = heimdallWithBackend({authenticate:async(_handle,{clientId})=>({issuer:"trusted",subject:"reader",clientId}),tenant:()=>({require:async()=>{}})}, {clientId:"web",workspace:"north",permissions:{"operation:shop/public":"@public","operation:shop/mixed":"@public","operation:shop/dep":"orders.read"},mcpResource:{resource:"https://api.example/mcp",authorizationServers:["https://id.example"]},verifyMcpToken:()=>Effect.succeed({sessionHandle:"session",issuer:"trusted",subject:"reader",workspace:"north",permissions:["orders.read"]})});
  run([{feature:"shop",name:"public",http:true,mcp:true,execute:Effect.succeed},{feature:"shop",name:"mixed",http:true,mcp:true,dependencies:["operation:shop/dep"],execute:Effect.succeed}],{access:policy})`
  const child = spawn(process.execPath,["--input-type=module","--eval",script],{env:{...process.env,GROOT_ADDR:"127.0.0.1:0",NO_COLOR:"1"},stdio:["ignore","pipe","pipe"]})
  const exit=once(child,"exit"); t.after(async()=>{if(child.exitCode===null&&child.signalCode===null)child.kill("SIGKILL");await exit})
  let logs=""; child.stdout.on("data",chunk=>logs+=chunk); child.stderr.on("data",chunk=>logs+=chunk)
  let address:string|undefined;for(let i=0;i<80;i++){address=/Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(logs)?.[1];if(address)break;await setTimeout(50)} assert.ok(address,logs)
  const headers={"content-type":"application/json",accept:"application/json, text/event-stream",authorization:"Bearer oauth"}
  const init=await fetch(address+"/mcp",{method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}})})
  const session=init.headers.get("mcp-session-id");assert.ok(session)
  const requestHeaders={...headers,"mcp-session-id":session,"mcp-protocol-version":"2025-11-25"}
  await fetch(address+"/mcp",{method:"POST",headers:requestHeaders,body:JSON.stringify({jsonrpc:"2.0",method:"notifications/initialized"})})
  const reply=await (await fetch(address+"/mcp",{method:"POST",headers:requestHeaders,body:JSON.stringify({jsonrpc:"2.0",id:2,method:"tools/list",params:{}})})).json()
  const tools=reply.result.tools as {name:string;_meta:Record<string,any>}[]
  assert.deepEqual(tools.find(tool=>tool.name==="shop_public")?._meta["groot.dev/access"],{scheme:"none",authorization:"public",discovery:"public"})
  assert.deepEqual(tools.find(tool=>tool.name==="shop_mixed")?._meta["groot.dev/access"],{scheme:"bearer",authorization:"operation",discovery:"authorized",resourceMetadata:"https://api.example/.well-known/oauth-protected-resource/mcp"})
})
