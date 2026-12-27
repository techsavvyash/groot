import assert from "node:assert/strict"
import { test } from "node:test"
import { Effect } from "effect"
import { mcpIntrospector, Unauthenticated, type MCPIntrospection, type OAuthIdentity } from "../src/access.ts"

const resource = { resource: "https://api.example/mcp", authorizationServers: ["https://id.example"], scopesSupported: ["read", "write", "unused"] }
const config = (): MCPIntrospection => ({ issuer:"https://id.example", endpoint:"https://id.example/introspect", clientId:"app:client", clientSecret:"s e+c:r", allowedClients:["web"], scopePermissions:{read:["orders.read"],write:["orders.write","orders.read"]} })
const active = () => ({active:true,iss:"https://id.example",aud:"https://api.example/mcp",sub:"oauth-subject",client_id:"web",token_type:"Bearer",exp:Math.floor(Date.now()/1000)+300,scope:"read write other"})
const session = {sessionHandle:"linked-handle",issuer:"heimdall",subject:"person",workspace:"north"}
const link = (_identity: OAuthIdentity) => Effect.succeed(session)
const failure = (effect: Effect.Effect<unknown, unknown>) => Effect.runPromise(Effect.flip(effect))

test("introspection posts basic credentials and links only verified identity", async t => {
 let calls=0, received:OAuthIdentity|undefined
 t.mock.method(globalThis,"fetch",async (input: string | URL | Request, init?: RequestInit) => {
  calls++; assert.equal(input,"https://id.example/introspect");assert.equal(init?.redirect,"manual")
  const headers = new Headers(init?.headers)
  assert.equal(headers.get("authorization"),"Basic " + Buffer.from("app%3Aclient:s+e%2Bc%3Ar").toString("base64"))
  assert.equal(headers.get("accept"),"application/json")
  assert.equal(init?.body,"token=opaque-token&token_type_hint=access_token")
  return new Response(JSON.stringify(active()),{status:200})
 })
 const options=config(), clients=options.allowedClients as string[], mapping=options.scopePermissions.read as string[]
 const verify=mcpIntrospector(resource, options, identity => {received=identity; return Effect.succeed(session)})
 clients[0]="mutated";mapping[0]="private.change"
 assert.deepEqual(await Effect.runPromise(verify("opaque-token",resource.resource)),{...session,permissions:["orders.read","orders.write"]})
 assert.deepEqual(received,{issuer:"https://id.example",subject:"oauth-subject",clientId:"web",scopes:["read","write","other"]})
 assert.equal(calls,1)
 const missingScope=active();delete (missingScope as {scope?:string}).scope
 t.mock.method(globalThis,"fetch",async () => new Response(JSON.stringify(missingScope)))
 assert.deepEqual((await Effect.runPromise(verify("opaque-token",resource.resource))).permissions,[])
})

test("untrusted claims, malformed JSON and duplicate keys fail authentication without linking", async t => {
 let body="", links=0
 t.mock.method(globalThis,"fetch",async () => new Response(body,{status:200}))
 const verify=mcpIntrospector(resource,config(),identity=>{links++;return link(identity)})
 const now=Math.floor(Date.now()/1000)
 const invalid = [
  {active:false}, {iss:"https://evil.example"}, {aud:"https://other.example/mcp"}, {aud:[resource.resource,4]},
  {sub:""}, {client_id:"other"}, {token_type:"Basic"}, {exp:now}, {exp:now+1.5}, {iat:now+10}, {nbf:now+10},
  {cnf:{}}, {token_use:"refresh"}, {scope:"read  write"}, {scope:"read\nwrite"}, {scope:123},
 ]
 for(const change of invalid){body=JSON.stringify({...active(),...change});assert.deepEqual(await failure(verify("opaque-token",resource.resource)),{code:"unauthenticated"},body)}
 for(const raw of ['{"active":true,"active":true}', '{"a":1,"\\u0061":2}', JSON.stringify(active()).replace(/"exp":\d+/, '"exp":1e10'), '{']) {
  body=raw;assert.deepEqual(await failure(verify("opaque-token",resource.resource)),{code:"unauthenticated"})
 }
 body=JSON.stringify({...active(),aud:["https://other.example/mcp",resource.resource]})
 assert.equal((await Effect.runPromise(verify("opaque-token",resource.resource))).subject,"person")
 assert.equal(links,1)
 assert.deepEqual(await failure(verify("opaque-token","https://other.example/mcp")),{code:"unauthenticated"})
 assert.deepEqual(await failure(verify("bad token",resource.resource)),{code:"unauthenticated"})
})

test("network, redirects, oversize and link failures are redacted", async t => {
 let status=200,body=JSON.stringify(active()),throws=false
 t.mock.method(globalThis,"fetch",async () => {if(throws) throw new Error("private backend error");return new Response(body,{status})})
 const verify=mcpIntrospector(resource,config(),link)
 for(const code of [301,302,400,401,500]) {status=code;const error=await failure(verify("opaque-token",resource.resource));assert.equal((error as Error).message,"Access verification unavailable")}
 status=200;body=" ".repeat(65537);assert.equal((await failure(verify("opaque-token",resource.resource)) as Error).message,"Access verification unavailable")
 throws=true;assert.equal((await failure(verify("opaque-token",resource.resource)) as Error).message,"Access verification unavailable")
 throws=false;body=JSON.stringify(active())
 const denied=mcpIntrospector(resource,config(),()=>Effect.fail({code:"unauthenticated",secret:"private"}))
 assert.deepEqual(await failure(denied("opaque-token",resource.resource)),{code:"unauthenticated"})
 const broken=mcpIntrospector(resource,config(),()=>Effect.die(new Error("private link error")))
 assert.equal((await failure(broken("opaque-token",resource.resource)) as Error).message,"Access verification unavailable")
 const malformed=mcpIntrospector(resource,config(),()=>Effect.succeed({...session,workspace:"bad workspace"}))
 assert.deepEqual(await failure(malformed("opaque-token",resource.resource)),{code:"unauthenticated"})
})

test("configuration fails closed for insecure endpoints, clients and scope policies", () => {
 for (const options of [
  {...config(),endpoint:"http://id.example/introspect"}, {...config(),endpoint:"https://user:pass@id.example/introspect"},
  {...config(),endpoint:"https://id.example/introspect?secret=value"}, {...config(),issuer:"https://other.example"},
  {...config(),clientSecret:""}, {...config(),allowedClients:[]}, {...config(),scopePermissions:{}},
  {...config(),scopePermissions:{admin:["orders.read"]}}, {...config(),scopePermissions:{read:["bad permission"]}},
  {...config(),scopePermissions:{read:[]}},
 ]) assert.throws(()=>mcpIntrospector(resource,options,link),/Invalid MCP introspection configuration/)
})

test("cancellation interrupts the in-flight request", async t => {
 let cancelled=false, started!:()=>void
 const ready=new Promise<void>(resolve=>{started=resolve})
 t.mock.method(globalThis,"fetch",(_input: string | URL | Request, init?: RequestInit) => new Promise<Response>((_resolve,reject)=>{
  started(); init?.signal?.addEventListener("abort",()=>{cancelled=true;reject(new Error("private abort"))})
 }))
 const controller=new AbortController()
 const promise=Effect.runPromise(mcpIntrospector(resource,config(),link)("opaque-token",resource.resource),{signal:controller.signal})
 await ready;controller.abort();await assert.rejects(promise)
 assert.equal(cancelled,true)
})

test("introspection timeout aborts the request and returns a bounded error", {timeout: 8000}, async t => {
 let cancelled=false
 t.mock.method(globalThis,"fetch",(_input: string | URL | Request, init?: RequestInit) => new Promise<Response>((_resolve,reject)=>{
  init?.signal?.addEventListener("abort",()=>{cancelled=true;reject(new Error("private abort"))})
 }))
 const error=await failure(mcpIntrospector(resource,config(),link)("opaque-token",resource.resource))
 assert.equal((error as Error).message,"Access verification unavailable")
 assert.equal(cancelled,true)
})

test("a missing link and a token expiring during link resolution return an authentication challenge", async t => {
  const claims = active()
  t.mock.method(globalThis, "fetch", async () => new Response(JSON.stringify(claims)))
  const unlinked = mcpIntrospector(resource, config(), () => Effect.fail(new Unauthenticated()))
  assert.deepEqual(await failure(unlinked("opaque-token", resource.resource)), { code:"unauthenticated" })
  const expired = mcpIntrospector(resource, config(), () => Effect.sync(() => {
    t.mock.method(Date,"now",()=> (claims.exp + 1) * 1000)
    return session
  }))
  assert.deepEqual(await failure(expired("opaque-token", resource.resource)), { code:"unauthenticated" })
})
