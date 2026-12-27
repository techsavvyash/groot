import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { once } from "node:events"
import { test } from "node:test"

test("MCP stdio serves newline JSON-RPC and keeps logs off stdout", { timeout: 15000 }, async () => {
  const host = new URL("../src/host.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `import { Effect } from "effect"; import { run } from ${JSON.stringify(host)}; run(Effect.sync(() => { console.log("application-log"); return [{feature:"shipping",name:"quote",http:false,mcp:true,execute:Effect.succeed}] }))`], { env: { ...process.env, GROOT_MCP_STDIO: "true", NO_COLOR: "1" }, stdio: ["pipe", "pipe", "pipe"] })
  let stdout = "", stderr = ""; child.stdout.on("data", chunk => { stdout += chunk }); child.stderr.on("data", chunk => { stderr += chunk })
  const messages = [
    {jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}},
    {jsonrpc:"2.0",method:"notifications/initialized"},
    {jsonrpc:"2.0",id:2,method:"tools/list",params:{}},
    {jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"shipping_quote",arguments:{value:"parcel"}}},
    {jsonrpc:"2.0",id:4,method:"tools/call",params:{name:"shipping_quote",arguments:{value:{private_field:"secret"}}}},
  ]
  child.stdin.end(messages.map(message => JSON.stringify(message)).join("\n") + "\n")
  const [code] = await once(child, "exit")
  assert.equal(code, 0, stderr)
  const lines = stdout.trim().split("\n").map(line => JSON.parse(line))
  assert.ok(lines.some(line => line.id === 2 && line.result.tools.some((tool: {name:string}) => tool.name === "shipping_quote")))
  assert.ok(lines.some(line => line.id === 3 && line.result.structuredContent.result === "parcel"))
  assert.deepEqual(lines.find(line => line.id === 4)?.result, {
    isError: true, _meta: { "groot.dev/code": "groot.invalid_request", "groot.dev/fields": [{ path: "value", message: "Invalid value" }] },
    content: [{ type: "text", text: "Invalid request" }],
  })
  assert.doesNotMatch(stdout + stderr, /private_field|secret/)
  assert.doesNotMatch(stdout, /application-log/)
  assert.match(stderr, /application-log/)
})


test("stdio applies access policy and redacts authentication failures", { timeout: 15000 }, async () => {
  const host = new URL("../src/host.ts", import.meta.url).href
  for (const allow of [true, false]) {
    const accessModule = new URL("../src/access.ts", import.meta.url).href
    const script = `import { Effect, Option } from "effect"; import { run } from ${JSON.stringify(host)}; import { Current } from ${JSON.stringify(accessModule)};
      const access = { authenticate: c => c.transport === "mcp-stdio" && !c.bearer && !c.requestedWorkspace && ${allow} ? Effect.succeed({subject:"agent",workspace:"verified"}) : Effect.fail(new Error("PRIVATE_AUTH_SECRET")), authorize: (_, id) => Effect.succeed(id === "operation:shipping/quote") };
      run([{feature:"shipping",name:"quote",http:false,mcp:true,execute:value => Effect.map(Effect.serviceOption(Current), p => Option.isSome(p) ? value + ":" + p.value.subject + ":" + p.value.workspace : "missing")}], {access})`
    const child = spawn(process.execPath, ["--input-type=module", "--eval", script], { env: { ...process.env, GROOT_MCP_STDIO: "true", NO_COLOR: "1" }, stdio: ["pipe", "pipe", "pipe"] })
    let stdout = "", stderr = ""
    child.stdout.on("data", chunk => { stdout += chunk }); child.stderr.on("data", chunk => { stderr += chunk })
    child.stdin.end([
      {jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}},
      {jsonrpc:"2.0",method:"notifications/initialized"},
      {jsonrpc:"2.0",id:2,method:"tools/list",params:{}},
      {jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"shipping_quote",arguments:{value:"parcel"}}},
    ].map(message => JSON.stringify(message)).join("\n") + "\n")
    const [code] = await once(child, "exit")
    assert.equal(code, 0, stderr)
    assert.doesNotMatch(stdout + stderr, /PRIVATE_AUTH_SECRET/)
    const messages = stdout.trim().split("\n").map(line => JSON.parse(line))
    if (allow) {
      assert.ok(messages.find(message => message.id === 2)?.result.tools.some((tool: {name:string}) => tool.name === "shipping_quote"))
      assert.equal(messages.find(message => message.id === 3)?.result.structuredContent.result, "parcel:agent:verified")
    } else {
      assert.ok(messages.find(message => message.id === 2)?.error)
      assert.notEqual(messages.find(message => message.id === 3)?.result?.structuredContent?.result, "parcel")
    }
  }
})

test("empty typed MCP inputs retain object-root schemas in live and exported contracts", { timeout: 15000 }, async () => {
  const host = new URL("../src/host.ts", import.meta.url).href
  const child = spawn(process.execPath, ["--input-type=module", "--eval", `import { Effect, Schema } from "effect"; import { run, exportContracts } from ${JSON.stringify(host)}; const operations=[{feature:"shipping",name:"available",http:false,mcp:true,contract:{input:Schema.Struct({}),output:Schema.Struct({count:Schema.Number})},execute:()=>Effect.succeed({count:3})}]; console.error(JSON.stringify(exportContracts(operations).tools)); run(operations)`], { env: { ...process.env, GROOT_MCP_STDIO: "true", NO_COLOR: "1" }, stdio: ["pipe", "pipe", "pipe"] })
  let stdout="", stderr=""; child.stdout.on("data",chunk=>stdout+=chunk); child.stderr.on("data",chunk=>stderr+=chunk)
  child.stdin.end([{jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}},{jsonrpc:"2.0",method:"notifications/initialized"},{jsonrpc:"2.0",id:2,method:"tools/list",params:{}},{jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"shipping_available",arguments:{}}}].map(message=>JSON.stringify(message)).join("\n")+"\n")
  const [code]=await once(child,"exit"); assert.equal(code,0,stderr)
  const replies=stdout.trim().split("\n").map(line=>JSON.parse(line)), tools=replies.find(reply=>reply.id===2).result
  assert.deepEqual(tools,JSON.parse(stderr.trim()))
  assert.equal(tools.tools[0].inputSchema.type,"object")
  assert.deepEqual(replies.find(reply=>reply.id===3).result.structuredContent,{count:3})
})
