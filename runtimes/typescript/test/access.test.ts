import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { once } from "node:events"
import { setTimeout } from "node:timers/promises"
import { test } from "node:test"

test("policy authenticates HTTP and filters MCP discovery without leaking errors", { timeout: 15000 }, async t => {
  const host = new URL("../src/host.ts", import.meta.url).href, access = new URL("../src/access.ts", import.meta.url).href, transports = new URL("../src/transports.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `
    import { Effect } from "effect"; import { HttpServerResponse } from "effect/http"; import { run } from ${JSON.stringify(host)}; import { Unauthenticated } from ${JSON.stringify(access)}; import { Custom } from ${JSON.stringify(transports)};
    const access = { authenticate: c => c.bearer === "outage" ? Effect.fail(new Error("private-auth-diagnostic")) : ["reader","editor"].includes(c.bearer) ? Effect.succeed({subject:c.bearer,workspace:"verified"}) : Effect.fail(new Unauthenticated()), authorize: (p,id) => Effect.succeed(id !== "operation:shipping/tax" || p.subject === "editor") };
    run([{feature:"shipping",name:"quote",http:true,mcp:true,execute:Effect.succeed},{feature:"shipping",name:"compare",http:true,mcp:true,dependencies:["operation:shipping/quote","operation:shipping/tax"],execute:Effect.succeed}], {access, custom:[Custom.authorized("events", [{method:"GET",path:"/custom",operation:"operation:shipping/tax",handler:Effect.succeed(HttpServerResponse.text("allowed"))}])]});
  `], { env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", NO_COLOR: "1" }, stdio: ["ignore", "pipe", "pipe"] })
  const exit = once(child, "exit"); t.after(async () => { if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL"); await exit })
  let output = ""; child.stdout!.on("data", chunk => { output += chunk }); child.stderr!.on("data", chunk => { output += chunk })
  let address: string | undefined
  for (let i = 0; i < 80; i++) { address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(output)?.[1]; if (address) break; await setTimeout(50) }
  assert.ok(address, output)
  const request = (route: string, token = "", payload: unknown = {value:"x"}, headers: Record<string,string> = {}) => fetch(address + route, { method: "POST", headers: { "content-type":"application/json", ...(token ? {authorization:`Bearer ${token}`} : {}), ...headers }, body: JSON.stringify(payload) })
  assert.equal((await fetch(address + "/healthz")).status, 200)
  assert.equal((await fetch(address + "/readyz")).status, 200)
  assert.equal((await request("/v1/shipping/quote")).status, 401)
  assert.equal((await request("/v1/shipping/quote", "outage")).status, 503)
  assert.equal((await request("/v1/shipping/quote", "reader")).status, 200)
  assert.equal((await request("/v1/shipping/compare", "reader")).status, 403)
  assert.equal((await request("/v1/shipping/compare", "editor")).status, 200)
  assert.equal((await fetch(address + "/custom", {headers:{authorization:"Bearer reader"}})).status, 403)
  assert.equal((await fetch(address + "/custom", {headers:{authorization:"Bearer editor"}})).status, 200)

  const headers: Record<string,string> = { accept:"application/json, text/event-stream" }
  const init = await request("/mcp", "reader", {jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}}, headers)
  const session = init.headers.get("mcp-session-id"); assert.ok(session)
  headers["mcp-session-id"] = session; headers["mcp-protocol-version"] = "2025-11-25"
  await request("/mcp", "reader", {jsonrpc:"2.0",method:"notifications/initialized"}, headers)
  const list = await (await request("/mcp", "reader", {jsonrpc:"2.0",id:2,method:"tools/list",params:{}}, headers)).json() as {result:{tools:{name:string}[]}}
  assert.deepEqual(list.result.tools.map(tool => tool.name), ["shipping_quote"])
  const denied = await (await request("/mcp", "reader", {jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"shipping_compare",arguments:{value:"x"}}}, headers)).json() as {result?:{isError?:boolean};error?:unknown}
  assert.equal(denied.result?.isError, true, JSON.stringify(denied))

  assert.doesNotMatch(output, /private-auth-diagnostic/)
})
