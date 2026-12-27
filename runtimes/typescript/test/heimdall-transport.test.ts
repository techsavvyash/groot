import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { once } from "node:events"
import { test } from "node:test"
import { setTimeout } from "node:timers/promises"
import { Effect, Exit } from "effect"
import * as Access from "../src/access.ts"
import { cookieCredential, transportOptions } from "../src/access-http.ts"

const origin = "https://books.example.test"
const cookie = { name: "__Host-books", origins: [origin] }
const metadata = "/.well-known/oauth-protected-resource/mcp"
const resource = { resource: origin + "/mcp", authorizationServers: ["https://id.example.test/books"] }

test("transport declarations, credentials and SDK actor recovery fail closed", async () => {
  for (const sessionCookie of [
    { ...cookie, name: "bad;cookie" }, { ...cookie, origins: [] },
    ...["http://books.test", "https://a.test/", "https://a.test?a=b", "https://a@b.test", "https://UPPER.test", "https://x:443", "https://x:", "https://x:65536", "https://127.1", "https://x..test", "https://x:0", "*"].map(value => ({...cookie, origins:[value]}))
  ]) assert.throws(() => transportOptions({ sessionCookie }))
  for (const mcpResource of [
    {...resource, resource: origin + "/mcp?foo"}, {...resource, resource: origin + "/other"},
    {...resource, authorizationServers:[]}, {...resource, authorizationServers:["http://insecure.test"]},
    {...resource, scopesSupported:["a b"]}
  ]) assert.throws(() => transportOptions({mcpResource}))
  for (const value of ["https://localhost:9443", "https://127.0.0.1", "https://[::1]:8443", origin])
    assert.doesNotThrow(() => transportOptions({sessionCookie: {...cookie, origins: [value]}}))
  const headers = { origin, cookie: "__Host-books=good" }
  assert.equal(cookieCredential(cookie, "GET", {cookie: "__Host-books=not valid"}), 401)
  assert.equal(cookieCredential(cookie,"GET",{cookie:headers.cookie}),"good")
  assert.equal(cookieCredential(cookie,"POST",{cookie:headers.cookie}),403)
  assert.equal(cookieCredential(cookie,"POST",{...headers, "sec-fetch-site":"cross-site"}),403)
  assert.equal(cookieCredential(cookie,"POST",{...headers,authorization:"bad"}),401)
  assert.equal(cookieCredential(cookie,"POST",{...headers,cookie:headers.cookie+"; __Host-books=good"}),401)
  assert.ok(Exit.isFailure(await Effect.runPromiseExit(Access.currentHeimdall())))
  assert.ok(Exit.isFailure(await Effect.runPromiseExit(Effect.provideService(
    Access.currentHeimdall(), Access.Current, {subject:"forged", workspace:"north"},
  ))))
  const backend = { authenticate: async () => ({subject:"account",issuer:origin,clientId:"web"}), tenant:()=>({require:async()=>{}}) }
  const options = { clientId:"web", workspace:"north", permissions: {} }
  const grant = {sessionHandle:"good",issuer:origin,subject:"account",workspace:"north",permissions:["profile.read"]}
  assert.throws(() => Access.heimdallWithBackend(backend, {...options,mcpResource:resource}))
  assert.throws(() => Access.heimdallWithBackend(backend, {...options,verifyMcpToken:()=>Effect.succeed(grant)}))
  const policy = Access.heimdallWithBackend(backend, {...options,mcpResource:resource,verifyMcpToken: token=>Effect.succeed({...grant,sessionHandle:token})})
  const result = await Effect.runPromise(Access.check(policy, {bearer:"token",transport:"mcp",requestedWorkspace:"",peer:"",proxied:false},[]))
  assert.ok(!result.allowed && result.status===401)
  const check = (override: Partial<Access.MCPGrant>) => {
    const scoped = Access.heimdallWithBackend(backend, {
      ...options, mcpResource:resource, permissions:{"operation:profile/me":"profile.read"},
      verifyMcpToken:()=>Effect.succeed({...grant,...override}),
    })
    return Effect.runPromise(Access.check(scoped, {bearer:"token",transport:"mcp",requestedWorkspace:"",peer:"",proxied:false},["operation:profile/me"]))
  }
  assert.ok((await check({})).allowed)
  const dynamic = Access.heimdallWithBackend(backend, {clientId: "web",workspaceFromRequest: true,
    permissions: {"operation:profile/me":"profile.read"},mcpResource:resource, verifyMcpToken:()=>Effect.succeed({...grant,workspace:"south"})})
  const selected = await Effect.runPromise(Access.check(dynamic,{bearer:"token",transport:"mcp",requestedWorkspace:"",peer:"",proxied:false},["operation:profile/me"]))
  assert.ok(selected.allowed && selected.principal.workspace==="south")
  for (const [change, status] of [[{subject:"other"},401],[{issuer:"another"},401],[{permissions:["*"]},401],
      [{workspace:"south"},403],[{permissions:[]},403],[{permissions:["another.read"]},403]] as const) {
    const decision = await check(change)
    assert.ok(!decision.allowed && decision.status===status)
  }
})

function fixture() {
  return `
    import { Effect, Option } from "effect"
    import { HttpServerResponse } from "effect/http"
    import { Access, Custom, run } from ${JSON.stringify(new URL("../src/index.ts", import.meta.url).href)}
    const sdk = {
      authenticate: ({clientId, handle}) => handle === "session"
        ? Effect.succeed({ subject:"account", issuer:"issuer", clientId, private:"private-actor" })
        : Effect.fail({code:"unauthenticated"}),
      tenant: workspace => Effect.succeed({require: (actor, permission) =>
        process.env.EXPIRE_AFTER_LOGIN ? Effect.fail({code:"unauthenticated"}) :
        workspace === "north" && actor.private === "private-actor" && permission==="profile.read"
          ? Effect.void : Effect.fail({code:"forbidden"})}),
    }
    const access = Access.heimdallEffect(Effect.succeed(sdk), {
      clientId:"web", mcpClientId:"tools", workspace:"north", workspaceFromRequest:true,
      ...(process.env.EXPIRE_AFTER_LOGIN ? {stdioSession:Effect.succeed("session")} : {}),
      permissions:{
        "operation:profile/session":Access.Public, "operation:profile/me":"profile.read",
        "operation:profile/greet":Access.Public, "operation:profile/mixed":Access.Public,
        "operation:profile/webhook":Access.Public,
      },
      sessionCookie:${JSON.stringify(cookie)}, mcpResource:${JSON.stringify(resource)},
      verifyMcpToken:(token, resource)=>token==="hosted.token" && resource==="https://books.example.test/mcp"
        ? Effect.succeed({sessionHandle:"session",issuer:"issuer",subject:"account",workspace:"north",permissions:["profile.read"]}) : Effect.fail(new Access.Unauthenticated()),
    })
    const actor = () => Effect.gen(function*(){
      const {actor,client,workspace} = yield* Access.currentHeimdall()
      if (actor.private!=="private-actor" || client!==sdk) return "wrong client or actor"
      return actor.clientId + ":" + workspace
    })
    const guest = Effect.map(Effect.serviceOption(Access.Current), who=>Option.isSome(who) ? "identified" : "guest")
    run([
      {feature:"profile",name:"session",http:true,mcp:false,execute:value=>Effect.gen(function*(){
        const old = yield* Access.sessionCookieHandle
        yield* Access.setSessionCookie(value==="logout" ? "" : "session")
        return old ? "refreshed" : "issued"
      })},
      {feature:"profile",name:"me",http:true,mcp:true,execute:actor},
      {feature:"profile",name:"greet",http:true,mcp:true,execute:()=>guest},
      {feature:"profile",name:"mixed",http:true,mcp:true,dependencies:["operation:profile/me"],execute:actor},
    ], {access, custom:[Custom.authorized("events",[
      {method:"GET",path:"/:id",operation:"operation:profile/me",handler:Effect.map(actor(),HttpServerResponse.text)},
      {method:"GET",path:"/links/*",operation:"operation:profile/greet",handler:Effect.map(guest,HttpServerResponse.text)},
      {method:"GET",path:"/links/admin",operation:"operation:profile/me",handler:Effect.map(actor(),HttpServerResponse.text)},
      {method:"GET",path:"/literal/*",operation:"operation:profile/greet",handler:Effect.map(guest,HttpServerResponse.text)},
      {method:"GET",path:"/literal",operation:"operation:profile/me",handler:Effect.map(actor(),HttpServerResponse.text)},
      {method:"GET",path:"/share/:id",operation:"operation:profile/greet",handler:Effect.map(guest,HttpServerResponse.text)},
      {method:"GET",path:"/share/me",operation:"operation:profile/me",handler:Effect.map(actor(),HttpServerResponse.text)},
      {method:"POST",path:"/webhook",operation:"operation:profile/webhook",handler:Effect.map(guest,HttpServerResponse.text)},
      {method:"POST",path:"/protected",operation:"operation:profile/mixed",dependencies:["operation:profile/me"],handler:Effect.map(actor(),HttpServerResponse.text)},
    ])]})
  `
}

const init = {jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"guest",version:"1"},capabilities:{}}}
const initialized = {jsonrpc:"2.0",method:"notifications/initialized"}
const list = {jsonrpc:"2.0",id:2,method:"tools/list",params:{}}
const call = (name: string,id=3) => ({jsonrpc:"2.0",id,method:"tools/call",params:{name:"profile_"+name, arguments:{value:"hi"}}})

test("browser cookies, request actor and public/private operations share one HTTP and MCP listener", {timeout:20000},async t=>{
  const child = spawn(process.execPath,["--input-type=module","--eval",fixture()],{
    env:{...process.env,GROOT_ADDR:"127.0.0.1:0",GROOT_MCP_STDIO:"false",NO_COLOR:"1"},stdio:["ignore","pipe","pipe"],
  })
  const closed = once(child,"close")
  t.after(async()=>{ if (child.exitCode===null && child.signalCode===null) child.kill("SIGKILL"); await closed })
  let output=""
  child.stdout.on("data",c=>output+=c); child.stderr.on("data",c=>output+=c)
  let base:string|undefined
  for (let i=0;i<160 && child.exitCode===null;i++){base=/Listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(output)?.[1]; if(base)break; await setTimeout(50)}
  assert.ok(base,output)
  const post=(path:string,headers:Record<string,string>={},body:unknown={value:"hi"})=>fetch(base+path,{
    method:"POST",headers:{"content-type":"application/json",...headers},body:JSON.stringify(body),
  })
  assert.deepEqual(await (await post("/v1/profile/greet")).json(),{result:"guest"})
  assert.equal(await (await post("/webhook")).text(),"guest")
  assert.equal((await post("/protected")).status,401)
  assert.equal((await post("/v1/profile/mixed")).status,401)
  const issued = await post("/v1/profile/session",{origin})
  assert.equal(issued.status,200)
  const set = issued.headers.get("set-cookie") ?? ""
  for(const value of ["__Host-books=session","HttpOnly","Secure","SameSite=Lax","Path=/"])assert.ok(set.toLowerCase().includes(value.toLowerCase()),set)
  const browser = {origin, cookie:"__Host-books=session"}
  for (const path of ["/links","/links/","/links/123","/literal/item"]) {
    assert.equal(await (await fetch(base+path)).text(),"guest",path)
    assert.equal(await (await fetch(base+path,{headers:browser})).text(),"guest",path)
  }
  for (const path of ["/links/admin","/literal"]) {
    assert.equal((await fetch(base+path)).status,401,path)
    assert.equal(await (await fetch(base+path,{headers:browser})).text(),"web:north",path)
  }
  assert.equal(await (await fetch(base+"/share/invoice",{headers:browser})).text(),"guest")
  assert.equal((await fetch(base+"/share/me")).status,401)
  assert.equal(await (await fetch(base+"/share/me",{headers:browser})).text(),"web:north")
  assert.equal(await (await post("/protected",browser)).text(),"web:north")
  assert.deepEqual(await (await post("/v1/profile/me",browser)).json(),{result:"web:north"})
  assert.equal((await post("/v1/profile/me",{...browser,"x-groot-workspace":"south"})).status,403)
  assert.equal((await post("/v1/profile/me",{...browser,origin:"https://wrong.invalid"})).status,403)
  const refreshed = await post("/v1/profile/session",{origin,cookie:"__Host-books=stale"})
  assert.deepEqual(await refreshed.json(),{result:"refreshed"})
  const logout = await post("/v1/profile/session",browser,{value:"logout"})
  assert.match(logout.headers.get("set-cookie") ?? "", /(?:Expires=Thu, 01 Jan 1970|Max-Age=0)/i)

  const discover = await fetch(base+metadata)
  assert.equal(discover.status,200);assert.equal(discover.headers.get("access-control-allow-origin"),"*")
  assert.deepEqual(await discover.json(),{resource:resource.resource,authorization_servers:resource.authorizationServers,bearer_methods_supported:["header"]})
  assert.equal((await fetch(base+metadata,{method:"OPTIONS"})).status,204)
  const bad = await post("/mcp",{authorization:"Bearer session"},init)
  assert.equal(bad.status,401);assert.equal(bad.headers.get("www-authenticate"),'Bearer resource_metadata="'+origin+metadata+'"')
  for (const authenticated of [false,true]){
    const headers:Record<string,string>={accept:"application/json, text/event-stream"}
    if(authenticated)headers.authorization="Bearer hosted.token"
    const session=await post("/mcp",headers,init)
    assert.equal(session.status,200,await session.text())
    headers["mcp-session-id"]=session.headers.get("mcp-session-id")!
    headers["mcp-protocol-version"]="2025-11-25"
    await post("/mcp",headers,initialized)
    const rpc=async(body:unknown)=> (await post("/mcp",headers,body)).json() as Promise<{result:{tools:Array<{name:string}>,isError:boolean,structuredContent:unknown,_meta:Record<string,string>}}>
    const tools=await rpc(list)
    assert.deepEqual(tools.result.tools.map(t=>t.name).sort(),authenticated?["profile_greet","profile_me","profile_mixed"]:["profile_greet"])
    assert.deepEqual((await rpc(call("greet",4))).result.structuredContent,{result:"guest"})
    if(authenticated)assert.deepEqual((await rpc(call("mixed"))).result.structuredContent,{result:"tools:north"})
    else {
      const denied=await post("/mcp",headers,call("mixed"))
      assert.equal(denied.status,401)
      assert.equal(denied.headers.get("www-authenticate"),'Bearer resource_metadata="'+origin+metadata+'"')
      assert.equal((await post("/mcp",{...headers,authorization:"Bearer hosted.token"},list)).status,404)
    }
  }
  assert.doesNotMatch(output,/private-actor|hosted\.token/)
})

test("stdio lists and calls only public tools without an identity", {timeout:15000}, async()=>{
  const child=spawn(process.execPath,["--input-type=module","--eval",fixture()],{
    env:{...process.env,GROOT_MCP_STDIO:"true",NO_COLOR:"1"},stdio:["pipe","pipe","pipe"],
  })
  let output="",errors=""
  child.stdout.on("data",c=>output+=c);child.stderr.on("data",c=>errors+=c)
  child.stdin.end([init,initialized,list,call("greet"),call("me",4)].map(v=>JSON.stringify(v)).join("\n")+"\n")
  const [code]=await once(child,"close");assert.equal(code,0,errors)
  const messages=output.trim().split("\n").map(line=>JSON.parse(line))
  const result=(id:number)=>messages.find(m=>m.id===id)?.result
  assert.deepEqual(result(2)?.tools.map((item:{name:string})=>item.name),["profile_greet"])
  assert.equal(result(3)?.structuredContent.result,"guest")
  assert.equal(result(4)?._meta["groot.dev/code"],"groot.unauthenticated")
})

test("signed-in mixed stdio discovery fails if workspace authorization loses the identity", {timeout:15000}, async()=>{
  const child=spawn(process.execPath,["--input-type=module","--eval",fixture()],{
    env:{...process.env,GROOT_MCP_STDIO:"true",NO_COLOR:"1",EXPIRE_AFTER_LOGIN:"1"},stdio:["pipe","pipe","pipe"],
  })
  let output="",errors=""
  child.stdout.on("data",c=>output+=c);child.stderr.on("data",c=>errors+=c)
  child.stdin.end([init,initialized,list,call("greet")].map(v=>JSON.stringify(v)).join("\n")+"\n")
  const [code]=await once(child,"close");assert.equal(code,0,errors)
  const messages=output.trim().split("\n").map(line=>JSON.parse(line))
  const listing=messages.find(m=>m.id===2)
  assert.equal(listing?.result,undefined)
  assert.equal(listing?.error.message,"Authentication required")
  assert.equal(messages.find(m=>m.id===3)?.result.structuredContent.result,"guest")
})
