import assert from "node:assert/strict"
import { test } from "node:test"
import { Effect, Exit } from "effect"
import { createTestHeimdall } from "@techsavvyash/heimdall-sdk/testing"
import { HeimdallError } from "@techsavvyash/heimdall-sdk"
import type { Heimdall } from "@techsavvyash/heimdall-sdk"
import * as Access from "../src/access.ts"

// This compiles against the actual SDK's branded actor and Promise surface.
function acceptsProductionClient(client: Heimdall): Access.Policy {
  return Access.heimdall(client, {clientId:"web",workspace:"north",permissions:{}})
}
void acceptsProductionClient

const operation = "operation:documents/read"
const otherOperation = "operation:documents/publish"
const manifest = JSON.stringify({
  schemaVersion: 1, productId: "documents", version: 1,
  clients: { web: { redirectUris: ["https://documents.example.test/callback"] } },
  permissions: ["document.read", "document.publish"],
  roles: { reader: ["document.read"], owner: ["document.read", "document.publish"] },
  ownerRole: "owner", delegation: { owner: ["reader"] },
})
const now = 1_800_000_000_000
function fixture() {
  let clock = now
  const backend = createTestHeimdall(manifest, {
    issuer: "https://identity.example.test", environment: "test", policyVersion: "v1", clock: () => clock,
    clientPolicies: [
      {clientId:"web", principals:["human"], modes:["independent"], permissions:[{permission:"document.read",requiredScope:"app:read"}]},
      {clientId:"other", principals:["human"], modes:["independent"], permissions:[{permission:"document.read",requiredScope:"app:read"}]},
    ],
    identities: [
      {label:"good",subject:"same-user",clientId:"web",grantedScopes:["app:read"],expiresAt:now+10_000},
      {label:"restricted",subject:"same-user",clientId:"web",expiresAt:now+10_000},
      {label:"other-client",subject:"same-user",clientId:"other",grantedScopes:["app:read"],expiresAt:now+10_000},
      {label:"other-denied",subject:"same-user",clientId:"other",expiresAt:now+10_000},
    ],
    members: [{workspaceId:"north",subject:"same-user",roles:["reader"]}],
  })
  return { backend, setClock: (value: number) => { clock = value } }
}
const credentials = (bearer: string, requestedWorkspace = "", transport: Access.Credentials["transport"] = "http"): Access.Credentials => ({ bearer, requestedWorkspace, transport, peer:"127.0.0.1", proxied:false })
const run = <A>(effect: Effect.Effect<A>) => Effect.runPromise(effect)

test("official Heimdall fixture retains exact actor per request and rechecks revocation", async () => {
  const {backend,setClock} = fixture()
  const permissions = { [operation]:"document.read", [otherOperation]:"document.publish" }
  const policy = Access.heimdallWithBackend(backend, {clientId:"web",workspace:"north",permissions})
  permissions[operation] = "document.publish"
  assert.equal(Access.bindsSessionCredential(policy), true)
  const [good,restricted] = await Promise.all([
    run(Access.check(policy,credentials("good"),[])), run(Access.check(policy,credentials("restricted"),[])),
  ])
  assert.ok(good.allowed && restricted.allowed)
  assert.deepEqual(good.principal, {subject:"same-user",workspace:"north"})
  assert.ok(Object.isFrozen(good.principal))
  const [goodDecision, restrictedDecision] = await Promise.all([
    run(Access.authorize(policy,good.principal,[operation])),
    run(Access.authorize(policy,restricted.principal,[operation])),
  ])
  assert.equal(goodDecision.allowed,true)
  assert.deepEqual(restrictedDecision, {allowed:false,status:403,code:"groot.forbidden",message:"Access denied"})
  assert.equal((await run(Access.authorize(policy,good.principal,[operation,otherOperation]))).allowed,false)
  assert.deepEqual(await run(Access.authorize(policy,{subject:"same-user",workspace:"north"},[operation])), {allowed:false,status:401,code:"groot.unauthenticated",message:"Authentication required"})
  assert.equal((await run(Access.check(policy,credentials("good","south"),[])) as {status?:number}).status,403)
  assert.equal((await run(Access.check(policy,credentials("other-client"),[])) as {status?:number}).status,403)
  assert.equal((await run(Access.check(policy,credentials(""),[])) as {status?:number}).status,401)
  assert.equal((await run(Access.check(policy,credentials("good","","mcp-stdio"),[])) as {status?:number}).status,401)
  backend.setFailure("audit",true)
  assert.equal((await run(Access.authorize(policy,good.principal,[operation])) as {status?:number}).status,503)
  backend.setFailure("audit",false)
  setClock(now+10_000)
  assert.equal((await run(Access.authorize(policy,good.principal,[operation])) as {status?:number}).status,401)
})

test("production Promise boundary forwards cancellation and preserves opaque actors", async () => {
  const actor = {subject:"alice",issuer:"https://identity.example.test",clientId:"web", secret:"NEVER_EXPOSE"}
  let aborted = false
  const client: Access.HeimdallClient<typeof actor> = {
    authenticate: async (request, options) => {
      assert.deepEqual(request,{clientId:"web",handle:"session"})
      assert.equal(options.activity,false)
      assert.ok(options.signal instanceof AbortSignal)
      return actor
    },
    tenant: workspace => ({ require: async (received,permission,options) => {
      assert.equal(workspace,"north"); assert.equal(received,actor); assert.equal(permission,"document.read")
      assert.ok(options.signal instanceof AbortSignal)
    } }),
  }
  const policy = Access.heimdall(client,{clientId:"web",workspace:"north",permissions:{[operation]:"document.read"},stdioSession:Effect.succeed("session")})
  const accepted = await run(Access.check(policy,credentials("","","mcp-stdio"),[operation]))
  assert.ok(accepted.allowed)
  assert.deepEqual(Object.keys(accepted.principal).sort(),["subject","workspace"])
  assert.ok(!JSON.stringify(accepted).includes("NEVER_EXPOSE"))
  const failing = Access.heimdallWithBackend({
    authenticate: (_handle: string, options: {signal:AbortSignal}): Promise<typeof actor> => new Promise((_resolve,reject) => {
      options.signal.addEventListener("abort",() => {aborted=true;reject(new Error("SECRET"))},{once:true})
    }),
    tenant: () => ({require: async () => {}}),
  },{clientId:"web",workspace:"north",permissions:{[operation]:"document.read"}})
  const result = await Effect.runPromiseExit(Access.check(failing,credentials("session"),[]).pipe(Effect.timeout("20 millis")))
  assert.ok(Exit.isFailure(result)); assert.equal(aborted,true)
})

test("SDK failures are bounded and workspace and option validation fail closed", async () => {
  for (const [code,status] of [["unauthenticated",401],["forbidden",403],["unavailable",503],["audit_unavailable",503],["outcome_unknown",503]] as const) {
    const backend = {authenticate: async () => { throw new HeimdallError(code) },tenant: () => ({require: async () => {}})}
    const policy = Access.heimdallWithBackend(backend,{clientId:"web",workspace:"north",permissions:{[operation]:"document.read"}})
    const decision = await run(Access.check(policy,credentials("secret"),[]))
    assert.equal((decision as {status?:number}).status,status)
    assert.ok(!JSON.stringify(decision).includes("secret"))
  }
  const {backend}=fixture()
  for (const workspace of ["", "../north", "x/y", "x".repeat(129)])
    assert.throws(() => Access.heimdallWithBackend(backend,{clientId:"web",workspace,permissions:{}}),/invalid Heimdall access options/)
  assert.equal(Access.bindsSessionCredential({authenticate:()=>Effect.fail(new Error()),authorize:()=>Effect.succeed(false)}),false)
  const existing: Access.Policy = { authenticate: () => Effect.succeed({subject:"a",workspace:"north"}), authorize: () => Effect.fail(new Access.Unauthenticated()) }
  assert.equal((await run(Access.check(existing,credentials("good"),[operation])) as {status?:number}).status,503)
})

test("only valid opaque sessions and explicit canonical permissions reach the SDK", async () => {
  const actor = {subject:"alice",issuer:"https://identity.example.test",clientId:"web@mobile"}
  let calls = 0
  const backend: Access.HeimdallBackend<typeof actor> = {
    authenticate: async () => { calls++; return actor },
    tenant: () => ({require: async () => { calls++ }}),
  }
  const options = {clientId:"web@mobile",workspace:"north",permissions:{[operation]:"document.read"}}
  const policy = Access.heimdallWithBackend(backend,options)
  for (const handle of ["", "a.b.c", "a b", "x".repeat(129)]) {
    assert.equal((await run(Access.check(policy,credentials(handle),[])) as {status?:number}).status,401)
  }
  assert.equal(calls,0)
  assert.equal((await run(Access.check(policy,credentials("good","north"),["operation:documents/unknown"])) as {status?:number}).status,403)
  assert.equal(calls,1)
  const stdio = Access.heimdallWithBackend(backend,{...options,stdioSession:Effect.succeed("good")})
  assert.equal((await run(Access.check(stdio,credentials("spoofed","","mcp-stdio"),[])) as {status?:number}).status,401)
  assert.equal(calls,1)
  for (const permissions of [{"operation:documents":"document.read"}, {[operation]:"Document.Read"}, {[operation]:"document:read"}])
    assert.throws(() => Access.heimdallWithBackend(backend,{...options,permissions}),/invalid Heimdall access options/)
  assert.throws(() => Access.heimdall({tenant:backend.tenant},options),/requires a bound SDK client/)
})

test("authorization SDK failures and malformed actors fail closed", async () => {
  const actor = {subject:"alice",issuer:"https://identity.example.test",clientId:"web"}
  for (const [code,status] of [["unauthenticated",401],["forbidden",403],["unavailable",503],["audit_unavailable",503]] as const) {
    const backend = {authenticate:async()=>actor,tenant:()=>({require:async()=>{throw new HeimdallError(code)}})}
    const policy=Access.heimdallWithBackend(backend,{clientId:"web",workspace:"north",permissions:{[operation]:"document.read"}})
    assert.equal((await run(Access.check(policy,credentials("good"),[operation])) as {status?:number}).status,status)
  }
  for (const invalid of [{...actor,issuer:""},{...actor,subject:""},{...actor,subject:"\u0000alice"}]) {
    const backend = {authenticate:async()=>invalid,tenant:()=>({require:async()=>{}})}
    const policy=Access.heimdallWithBackend(backend,{clientId:"web",workspace:"north",permissions:{[operation]:"document.read"}})
    assert.equal((await run(Access.check(policy,credentials("good"),[])) as {status?:number}).status,401)
  }
})

test("trusted MCP client override binds each transport without changing actor identity", async () => {
  const {backend}=fixture()
  const options={clientId:"web",mcpClientId:"other",workspace:"north",permissions:{[operation]:"document.read"},stdioSession:Effect.succeed("other-client")}
  const policy=Access.heimdallWithBackend(backend,options)
  options.clientId="changed"; options.mcpClientId="changed"
  const [http,mcp,stdio] = await Promise.all([
    run(Access.check(policy,credentials("good","","http"),[operation])),
    run(Access.check(policy,credentials("other-client","","mcp"),[operation])),
    run(Access.check(policy,credentials("","","mcp-stdio"),[operation])),
  ])
  for(const result of [http,mcp,stdio]) { assert.ok(result.allowed); assert.deepEqual(result.principal,{subject:"same-user",workspace:"north"}) }
  assert.equal((await run(Access.check(policy,credentials("other-client","","http"),[operation])) as {status?:number}).status,403)
  assert.equal((await run(Access.check(policy,credentials("good","","mcp"),[operation])) as {status?:number}).status,403)
  assert.equal((await run(Access.check(policy,credentials("other-denied","","mcp"),[operation])) as {status?:number}).status,403)
  assert.equal((await run(Access.check(policy,credentials("restricted","","http"),[operation])) as {status?:number}).status,403)
})

test("production client receives the selected trusted client and rejects mismatched actors", async () => {
  const calls: {clientId:string;handle:string}[]=[]
  const client: Access.HeimdallClient<{subject:string;issuer:string;clientId:string}> = {
    authenticate: async (credential, options) => {
      assert.equal(options.activity,false); calls.push(credential)
      return {subject:"same-user",issuer:"https://identity.example.test",clientId:credential.handle === "wrong" ? "web" : credential.clientId}
    },
    tenant: () => ({require: async () => {}}),
  }
  const options={clientId:"web",mcpClientId:"agent@device",workspace:"north",permissions:{[operation]:"document.read"},stdioSession:Effect.succeed("stdio")}
  const policy=Access.heimdall(client,options)
  options.clientId="modified"; options.mcpClientId="modified"
  assert.equal((await run(Access.check(policy,credentials("http","","http"),[operation]))).allowed,true)
  assert.equal((await run(Access.check(policy,credentials("mcp","","mcp"),[operation]))).allowed,true)
  assert.equal((await run(Access.check(policy,credentials("","","mcp-stdio"),[operation]))).allowed,true)
  assert.equal((await run(Access.check(policy,credentials("wrong","","mcp"),[operation])) as {status?:number}).status,403)
  assert.deepEqual(calls,[
    {clientId:"web",handle:"http"}, {clientId:"agent@device",handle:"mcp"},
    {clientId:"agent@device",handle:"stdio"}, {clientId:"agent@device",handle:"wrong"},
  ])
  for (const mcpClientId of ["", "bad/name", "bad@@client", "x".repeat(129)])
    assert.throws(()=>Access.heimdall(client,{...options,mcpClientId}),/invalid Heimdall access options/)
})
