import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { once } from "node:events"
import { createInterface } from "node:readline"
import { test } from "node:test"

test("each stdio request authenticates once before per-tool discovery", {timeout:15000}, async t => {
  const host = new URL("../src/host.ts",import.meta.url).href
  const access = new URL("../src/access.ts",import.meta.url).href
  const script = `import { Effect } from "effect"; import { run } from ${JSON.stringify(host)}; import { heimdallWithBackend } from ${JSON.stringify(access)};
    let sessions=0;
    const policy=heimdallWithBackend({
      authenticate: async handle => { if (handle === "outage") throw {code:"audit_unavailable",secret:"PRIVATE_AUTH_CANARY"}; return {subject:handle,issuer:"https://identity.example.test",clientId:"web"} },
      tenant: () => ({ require: async (actor,permission) => {if (permission !== "docs." + actor.subject) throw {code:"forbidden"} } }),
    }, {clientId:"web",workspace:"north",permissions:{"operation:shop/alpha":"docs.alpha","operation:shop/beta":"docs.beta"},
      stdioSession:Effect.sync(() => { sessions++; console.error("AUTHCOUNT:"+sessions); return sessions === 4 ? "outage" : sessions % 2 ? "alpha" : "beta" })});
    run([{feature:"shop",name:"alpha",http:false,mcp:true,execute:Effect.succeed},{feature:"shop",name:"beta",http:false,mcp:true,execute:Effect.succeed}],{access:policy})`
  const child=spawn(process.execPath,["--input-type=module","--eval",script],{env:{...process.env,GROOT_MCP_STDIO:"true",NO_COLOR:"1"},stdio:["pipe","pipe","pipe"]})
  const exit=once(child,"exit")
  t.after(async()=>{if(child.exitCode===null && child.signalCode===null) child.kill("SIGKILL"); await exit})
  let stderr=""; child.stderr.on("data",chunk=>{stderr+=chunk})
  const lines=createInterface({input:child.stdout})[Symbol.asyncIterator]()
  const send=(message:unknown)=>child.stdin.write(JSON.stringify(message)+"\n")
  const receive=async()=>{const line=await lines.next();assert.equal(line.done,false,stderr);return JSON.parse(line.value!)}
  send({jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}})
  assert.equal((await receive()).id,1)
  send({jsonrpc:"2.0",method:"notifications/initialized"})
  send({jsonrpc:"2.0",id:2,method:"tools/list",params:{}})
  const first=await receive()
  assert.deepEqual(first.result.tools.map((tool:{name:string})=>tool.name),["shop_alpha"],stderr)
  send({jsonrpc:"2.0",id:3,method:"tools/list",params:{}})
  const second=await receive()
  assert.deepEqual(second.result.tools.map((tool:{name:string})=>tool.name),["shop_beta"],stderr)
  send({jsonrpc:"2.0",id:4,method:"tools/call",params:{name:"shop_alpha",arguments:{value:"ok"}}})
  assert.equal((await receive()).result.structuredContent.result,"ok")
  send({jsonrpc:"2.0",id:5,method:"tools/list",params:{}})
  const outage=await receive()
  assert.ok(outage.error)
  assert.doesNotMatch(JSON.stringify(outage)+stderr,/PRIVATE_AUTH_CANARY/)
  send({jsonrpc:"2.0",id:6,method:"tools/list",params:{}})
  assert.deepEqual((await receive()).result.tools.map((tool:{name:string})=>tool.name),["shop_alpha"],stderr)
  child.stdin.end()
  assert.equal((await exit)[0],0,stderr)
  assert.equal((stderr.match(/AUTHCOUNT:/g)??[]).length,5,stderr)
})

test("cancelled stdio discovery aborts authentication and a new request retries", {timeout:15000}, async t => {
  const host = new URL("../src/host.ts",import.meta.url).href
  const access = new URL("../src/access.ts",import.meta.url).href
  const script = `import { Effect } from "effect"; import { run } from ${JSON.stringify(host)}; import { heimdallWithBackend } from ${JSON.stringify(access)};
    let sessions=0;
    const policy=heimdallWithBackend({
      authenticate: (handle,{signal}) => handle === "hold" ? new Promise((_resolve,reject) => { console.error("AUTH_STARTED"); signal.addEventListener("abort",() => {console.error("AUTH_ABORTED");reject(new Error("PRIVATE_CANCEL_CANARY"))},{once:true}) }) : Promise.resolve({subject:"alpha",issuer:"https://identity.example.test",clientId:"web"}),
      tenant: () => ({require: async () => {}}),
    },{clientId:"web",workspace:"north",permissions:{"operation:shop/alpha":"docs.alpha","operation:shop/beta":"docs.beta"},stdioSession:Effect.sync(()=>++sessions === 1 ? "hold" : "alpha")});
    run([{feature:"shop",name:"alpha",http:false,mcp:true,execute:Effect.succeed},{feature:"shop",name:"beta",http:false,mcp:true,execute:Effect.succeed}],{access:policy})`
  const child=spawn(process.execPath,["--input-type=module","--eval",script],{env:{...process.env,GROOT_MCP_STDIO:"true",NO_COLOR:"1"},stdio:["pipe","pipe","pipe"]})
  const exit=once(child,"exit")
  t.after(async()=>{if(child.exitCode===null && child.signalCode===null) child.kill("SIGKILL"); await exit})
  let stderr=""; child.stderr.on("data",chunk=>{stderr+=chunk})
  const lines=createInterface({input:child.stdout})[Symbol.asyncIterator]()
  const send=(message:unknown)=>child.stdin.write(JSON.stringify(message)+"\n")
  const receive=async()=>{const line=await lines.next();assert.equal(line.done,false,stderr);return JSON.parse(line.value!)}
  const waitFor=async(text:string)=>{for(let i=0;i<100&&!stderr.includes(text);i++) await new Promise(resolve=>setTimeout(resolve,20));assert.ok(stderr.includes(text),stderr)}
  send({jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}})
  assert.equal((await receive()).id,1)
  send({jsonrpc:"2.0",method:"notifications/initialized"})
  send({jsonrpc:"2.0",id:2,method:"tools/list",params:{}})
  await waitFor("AUTH_STARTED")
  send({jsonrpc:"2.0",method:"notifications/cancelled",params:{requestId:2,reason:"cancelled"}})
  await waitFor("AUTH_ABORTED")
  send({jsonrpc:"2.0",id:3,method:"tools/list",params:{}})
  let reply=await receive()
  if(reply.id===2) reply=await receive()
  assert.equal(reply.id,3)
  assert.deepEqual(reply.result.tools.map((tool:{name:string})=>tool.name),["shop_alpha","shop_beta"])
  child.stdin.end(); assert.equal((await exit)[0],0,stderr)
  assert.doesNotMatch(stderr,/PRIVATE_CANCEL_CANARY/)
})
