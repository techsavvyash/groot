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
  ]
  child.stdin.end(messages.map(message => JSON.stringify(message)).join("\n") + "\n")
  const [code] = await once(child, "exit")
  assert.equal(code, 0, stderr)
  const lines = stdout.trim().split("\n").map(line => JSON.parse(line))
  assert.ok(lines.some(line => line.id === 2 && line.result.tools.some((tool: {name:string}) => tool.name === "shipping_quote")))
  assert.ok(lines.some(line => line.id === 3 && line.result.structuredContent.result === "parcel"))
  assert.doesNotMatch(stdout, /application-log/)
  assert.match(stderr, /application-log/)
})


test("stdio applies access policy and redacts authentication failures", { timeout: 15000 }, async () => {
  const host = new URL("../src/host.ts", import.meta.url).href
  for (const allow of [true, false]) {
    const script = `import { Effect } from "effect"; import { run } from ${JSON.stringify(host)};
      const access = { authenticate: c => c.transport === "mcp-stdio" && !c.bearer && !c.requestedWorkspace && ${allow} ? Effect.succeed({subject:"agent",workspace:""}) : Effect.fail(new Error("PRIVATE_AUTH_SECRET")), authorize: (_, id) => Effect.succeed(id === "operation:shipping/quote") };
      run([{feature:"shipping",name:"quote",http:false,mcp:true,execute:Effect.succeed}], {access})`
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
      assert.equal(messages.find(message => message.id === 3)?.result.structuredContent.result, "parcel")
    } else {
      assert.ok(messages.find(message => message.id === 2)?.error)
      assert.notEqual(messages.find(message => message.id === 3)?.result?.structuredContent?.result, "parcel")
    }
  }
})
