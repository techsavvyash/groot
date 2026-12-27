import assert from "node:assert/strict"
import { test } from "node:test"
import { once } from "node:events"
import { spawn } from "node:child_process"
import { createInterface } from "node:readline"
import { Effect, Stream } from "effect"
import { guardMcpFrames } from "../src/mcp-frames.ts"

async function apply(chunks: readonly Uint8Array[], limit: number, guard: (text: string) => string) {
  const result = await Effect.runPromise(Stream.runCollect(guardMcpFrames(Stream.fromIterable(chunks), limit, guard)))
  return Buffer.concat(result.map(bytes => Buffer.from(bytes)))
}

test("frames are bounded, preserve byte boundaries and pass through invalid or incomplete input", async () => {
  const encode = (text: string) => Buffer.from(text, "utf8")
  const original = Buffer.concat([encode("é\r\nsmall\n"), Buffer.from([0xff, 10]), encode("unfinished")])
  const seen: string[] = []
  const output = await apply([...original].map(byte => Uint8Array.of(byte)), 20, text => { seen.push(text); return text === "small" ? "changed" : text })
  assert.deepEqual(output, Buffer.concat([encode("é\r\nchanged\n"), Buffer.from([0xff, 10]), encode("unfinished")]))
  assert.deepEqual(seen, ["é", "small"])

  const frames = encode("12345\n123456\nend\n")
  const calls: string[] = []
  const bounded = await apply([frames.subarray(0, 2), frames.subarray(2, 9), frames.subarray(9)], 5, text => { calls.push(text); return text === "12345" ? "ok" : text })
  assert.equal(bounded.toString(), "ok\n123456\nend\n")
  assert.deepEqual(calls, ["12345", "end"])

  const bom = Buffer.from([0xef, 0xbb, 0xbf, 0x78, 10])
  assert.deepEqual(await apply([bom], 8, text => text), bom)
})

test("stdio applies the integer guard before native tool decoding", { timeout: 15000 }, async (t) => {
  const host = new URL("../src/host.ts", import.meta.url).href
  const script = `import { Effect, Schema } from "effect"; import { run } from ${JSON.stringify(host)}; run([{feature:"shop",name:"count",http:false,mcp:true,contract:{input:Schema.Struct({count:Schema.Int}),output:Schema.Int},execute: input => Effect.succeed(input.count)}])`
  const child = spawn(process.execPath, ["--input-type=module", "--eval", script], { env: { ...process.env, GROOT_MCP_STDIO: "true", NO_COLOR: "1" }, stdio: ["pipe", "pipe", "pipe"] })
  const exit = once(child, "exit")
  t.after(async () => { if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL"); await exit })
  let stderr = ""
  child.stderr.on("data", chunk => { stderr += chunk })
  const lines = createInterface({ input: child.stdout })[Symbol.asyncIterator]()
  async function reply(id: number) {
    const line = await lines.next()
    assert.ok(!line.done, stderr)
    const message = JSON.parse(line.value)
    assert.equal(message.id, id, line.value)
    return message.result
  }
  child.stdin.write('{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"test","version":"1"},"capabilities":{}}}\n')
  assert.ok(await reply(1))
  child.stdin.write('{"jsonrpc":"2.0","method":"notifications/initialized"}\n')
  // A new write after each response forces separate frames without a timing assumption.
  for (const [id, prefix] of [[2, ""], [3, "\uFEFF"]] as const) {
    child.stdin.write(prefix + '{"jsonrpc":"2.0","id":' + id + ',"method":"tools/call","params":{"name":"shop_count","arguments":{"count":12.00000000000000001}}}\n')
    assert.equal((await reply(id))._meta["groot.dev/code"], "groot.invalid_request")
  }
  child.stdin.end()
  const [code] = await exit
  assert.equal(code, 0, stderr)
})

test("HTTP MCP aliases receive the integer guard and MCP access credentials", { timeout: 15000 }, async (t) => {
  const host = new URL("../src/host.ts", import.meta.url).href
  const script = `import { Effect, Schema } from "effect"; import { run } from ${JSON.stringify(host)}; const access = { authenticate: c => c.transport === "mcp" ? Effect.succeed({subject:"test",workspace:""}) : Effect.fail("wrong transport"), authorize: () => Effect.succeed(true) }; run([{feature:"shop",name:"count",http:false,mcp:true,contract:{input:Schema.Struct({count:Schema.Int}),output:Schema.Int},execute: input => Effect.succeed(input.count)}], {access})`
  const child = spawn(process.execPath, ["--input-type=module", "--eval", script], { env: { ...process.env, GROOT_ADDR: "127.0.0.1:0", NO_COLOR: "1" }, stdio: ["ignore", "pipe", "pipe"] })
  const exit = once(child, "exit")
  t.after(async () => { if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL"); await exit })
  let output = ""
  child.stdout!.on("data", chunk => { output += chunk }); child.stderr!.on("data", chunk => { output += chunk })
  let address: string | undefined
  for (let i = 0; i < 80; i++) {
    address = /Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(output)?.[1]
    if (address) break
    await new Promise(resolve => setTimeout(resolve, 50))
  }
  assert.ok(address, output)
  const headers = { "content-type": "application/json", accept: "application/json, text/event-stream" }
  const init = await fetch(address + "/mcp", { method: "POST", headers, body: JSON.stringify({jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}}) })
  assert.equal(init.status, 200)
  await init.text()
  const session = init.headers.get("mcp-session-id")!
  const sessionHeaders = { ...headers, "mcp-session-id": session, "mcp-protocol-version": "2025-11-25" }
  await fetch(address + "/mcp", { method:"POST", headers:sessionHeaders, body:JSON.stringify({jsonrpc:"2.0",method:"notifications/initialized"}) })
  for (const path of ["/mcp/", "/MCP", "/m%63p"]) {
    const response: Response = await fetch(address + path, { method:"POST", headers:sessionHeaders, body:'{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"shop_count","arguments":{"count":12.00000000000000001}}}' })
    assert.equal(response.status, 200, path)
    const reply = await response.json() as { result?: { isError?: boolean, _meta?: Record<string, string> } }
    assert.equal(reply.result?.isError, true, path)
    assert.equal(reply.result?._meta?.["groot.dev/code"], "groot.invalid_request", path)
  }
})
