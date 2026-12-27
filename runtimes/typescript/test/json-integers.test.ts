import assert from "node:assert/strict"
import { test } from "node:test"
import { Schema } from "effect"
import { integerInput, integerInputFields, mcpIntegerGuard } from "../src/json-integers.ts"

test("integer JSON tokens retain exactness before decoding", () => {
  const valid = integerInput(Schema.Struct({
    price: Schema.Int.check(Schema.isGreaterThanOrEqualTo(0)),
    optional: Schema.optionalKey(Schema.Int),
    rate: Schema.Number,
    text: Schema.String,
  }))
  for (const n of ["12", "12.0", "1.2e1", "1200e-2", "-0.00e-9", "0.012E+03", "0.000e-999999999"]) {
    assert.ok(valid('{"price":' + n + '}'), n)
  }
  for (const n of ["12.00000000000000001", "-12.00000000000000001", "0.999999999999999999",
    "1e-500", "12000000000000000001e-18", "1.00000000000000000001e2"]) {
    assert.equal(valid('{"price":' + n + '}'), false, n)
    assert.equal(valid('{"optional":' + n + '}'), false, n)
    assert.equal(valid('{"pr\\u0069ce":' + n + '}'), false, n)
    assert.ok(valid('{"price":1,"rate":' + n + ',"text":"' + n + '","other":{"price":' + n + '}}'), n)
  }
  assert.ok(valid('{"price":1.5}'), "ordinary fractions are left to Schema.Int")
  assert.ok(valid('{"price":1.0e'), "the native decoder handles syntax errors")
})

test("MCP numbers keep their exact source outside the rejected integer field", () => {
  assert.equal(mcpIntegerGuard(new Map([["echo", Schema.Struct({ value: Schema.String })]])), undefined)
  const guard = mcpIntegerGuard(new Map([["estimate", Schema.Struct({ units: Schema.Int, ratio: Schema.Number })]]))
  assert.ok(guard)
  const template = '{"jsonrpc":"2.0","method":"tools/call","id":4503599627370496.5,"params":{"name":"estimate","arguments":{"units":AMOUNT,"ratio":0.999999999999999999,"text":"12.00000000000000001"}}}'
  const frame = (number: string) => template.replace("AMOUNT", number)
  for (const token of ["12.00000000000000001", "0.999999999999999999", "1e-500", "1e500"]) {
    assert.equal(guard(frame(token)), frame("null"))
    assert.equal(guard("[" + frame("1.2e1") + "," + frame(token) + "]"), "[" + frame("1.2e1") + "," + frame("null") + "]")
    for (const value of [
      frame(token).replace("estimate", "unknown"), frame(token).replace("tools/call", "initialize"),
      frame(token).replace("units", "private"), frame(token).slice(0, -1), frame('"' + token + '"'),
    ]) assert.equal(guard(value), value)
  }
  for (const number of ["12.0", "1.2e1", "1.5", "-0", "120e-1", '{"rawJSON":"1e-500"}']) {
    const text = " \t" + frame(number) + " "
    assert.equal(guard(text), text)
  }
})

test("nested objects, optional fields, arrays and tuple positions retain integer precision", () => {
  const shape = Schema.Struct({
    invoice: Schema.Struct({ lines: Schema.Array(Schema.Struct({ units: Schema.Int, rate: Schema.Number })), optional: Schema.optionalKey(Schema.Int) }),
    tuple: Schema.Tuple([Schema.String, Schema.Int, Schema.Number]),
    ambiguous: Schema.Union([Schema.Int, Schema.Number]),
  })
  const exact = integerInput(shape)
  assert.deepEqual(integerInputFields(shape)('{"invoice":{"lines":[{"units":12.00000000000000001}]}}'), { valid: false, fields: ["invoice.lines[0].units"] })
  const guard = mcpIntegerGuard(new Map([["preview", shape]]))!
  const token = "12.00000000000000001"
  const frame = (body: string) => `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"preview","arguments":${body}}}`
  for (const body of [
    `{"invoice":{"lines":[{"units":${token}}]}}`,
    `{"invoice":{"optional":${token}}}`,
    `{"tuple":["x",${token},1]}`,
  ]) {
    assert.equal(exact(body), false, body)
    assert.match(guard(frame(body)), /null/)
  }
  for (const body of [
    `{"invoice":{"lines":[{"units":12,"rate":${token}}]}}`,
    `{"invoice":{"lines":[{"units":12}],"other":{"units":${token}}}}`,
    `{"tuple":["x",12,${token}]}`,
    `{"ambiguous":${token}}`,
    `{"invoice":{"lines":[{"units":12.0}]}}`,
  ]) {
    assert.equal(exact(body), true, body)
    assert.equal(guard(frame(body)), frame(body))
  }
  let recursive: Schema.Top
  recursive = Schema.suspend(() => Schema.Struct({ value: Schema.Int, next: Schema.optionalKey(recursive) })) as Schema.Top
  assert.equal(integerInput(Schema.Struct({ child: recursive }))(`{"child":{"value":${token}}}`), true)
})

test("nested exactness is enforced by HTTP, MCP HTTP and stdio", { timeout: 15000 }, async (t) => {
  const { spawn } = await import("node:child_process")
  const host = new URL("../src/host.ts", import.meta.url).href
  const script = `import { Effect, Schema } from "effect"; import { run } from ${JSON.stringify(host)};
    const input=Schema.Struct({invoice:Schema.Struct({lines:Schema.Array(Schema.Struct({units:Schema.Int,rate:Schema.Number}))})});
    run([{feature:"shop",name:"preview",http:true,mcp:true,contract:{input,output:Schema.Struct({ok:Schema.Boolean}),validationStatus:422},execute:()=>Effect.succeed({ok:true})}])`
  const token = "12.00000000000000001"
  const payload = `{"invoice":{"lines":[{"units":${token},"rate":${token}}]}}`
  const good = `{"invoice":{"lines":[{"units":12,"rate":${token}}]}}`
  const http = spawn(process.execPath, ["--input-type=module", "--eval", script], { env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", NO_COLOR:"1" }, stdio:["ignore","pipe","pipe"] })
  t.after(() => { if (http.exitCode === null && http.signalCode === null) http.kill("SIGKILL") })
  let output = ""; http.stdout.on("data", chunk => { output += chunk }); http.stderr.on("data", chunk => { output += chunk })
  let address: string | undefined
  for (let i = 0; i < 80; i++) { address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(output)?.[1]; if (address) break; await new Promise(resolve => setTimeout(resolve, 50)) }
  assert.ok(address, output)
  for (const [body, status] of [[payload,422],[good,200]] as const) {
    const response: Response = await fetch(address + "/v1/shop/preview", {method:"POST",headers:{"content-type":"application/json"},body})
    assert.equal(response.status, status)
  }
  const headers = {"content-type":"application/json",accept:"application/json, text/event-stream"}
  const init = await fetch(address + "/mcp", {method:"POST",headers,body:JSON.stringify({jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}})})
  const session = init.headers.get("mcp-session-id")!
  const sessionHeaders = {...headers,"mcp-session-id":session,"mcp-protocol-version":"2025-11-25"}
  await fetch(address + "/mcp", {method:"POST",headers:sessionHeaders,body:JSON.stringify({jsonrpc:"2.0",method:"notifications/initialized"})})
  const frame = (id: number, body: string) => `{"jsonrpc":"2.0","id":${id},"method":"tools/call","params":{"name":"shop_preview","arguments":${body}}}`
  for (const [body, invalid] of [[payload,true],[good,false]] as const) {
    const response: Response = await fetch(address + "/mcp", {method:"POST",headers:sessionHeaders,body:frame(2,body)})
    const reply = await response.json() as {result?:{isError?:boolean}}
    assert.equal(Boolean(reply.result?.isError), invalid)
  }
  const stdio = spawn(process.execPath, ["--input-type=module", "--eval", script], {env:{...process.env,GROOT_MCP_STDIO:"true",NO_COLOR:"1"},stdio:["pipe","pipe","pipe"]})
  let stdout = "", stderr = ""; stdio.stdout.on("data", chunk => { stdout += chunk }); stdio.stderr.on("data", chunk => { stderr += chunk })
  const exit = new Promise<number | null>(resolve => stdio.on("exit", resolve))
  stdio.stdin.end([
    JSON.stringify({jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}}),
    JSON.stringify({jsonrpc:"2.0",method:"notifications/initialized"}), frame(2,payload), frame(3,good),
  ].join("\n") + "\n")
  assert.equal(await exit, 0, stderr)
  const replies = stdout.trim().split("\n").map(line => JSON.parse(line))
  assert.equal(replies.find(reply => reply.id === 2)?.result?.isError, true)
  assert.deepEqual(replies.find(reply => reply.id === 3)?.result?.structuredContent, {ok:true})
})
