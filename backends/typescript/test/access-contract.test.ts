import assert from "node:assert/strict"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"
import { nativeOperationDependencies } from "../src/access-dependencies.ts"
import { readHeimdallAccess, readProtectedAccess, readHeimdallContractOptions } from "../src/access-contract.ts"

function fixture(run: (root: string, put: (file: string, content: string) => void) => void) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-access-contract-"))
  const put = (file: string, content: string) => { const full = path.join(root,file); fs.mkdirSync(path.dirname(full),{recursive:true}); fs.writeFileSync(full,content) }
  try { put("package.json",'{"type":"module"}'); run(root,put) }
  finally { fs.rmSync(root,{recursive:true,force:true}) }
}

test("recognizes trusted Heimdall policy factories and existing explicit policies without execution", () => fixture((root,put) => {
  const app = (body: string) => put("src/bootstrap/application.ts",body)
  app(`import { Groot as G, Access as A } from "@groot/typescript-runtime";
    export const Application = G.application({access:A.heimdall(client, options)});
    throw Error("never execute source")`)
  assert.equal(readProtectedAccess(root),true)
  assert.equal(readHeimdallAccess(root),true)
  app(`import { Groot as G, Access as Auth } from "@groot/typescript-runtime";
    export const Application = G.application({access:Auth.heimdallEffect(makeHeimdall(), options)});
    throw Error("never execute application")`)
  assert.equal(readProtectedAccess(root),true)
  assert.equal(readHeimdallAccess(root),true)
  put("src/bootstrap/access.ts",`import { Access as Auth } from "@groot/typescript-runtime";
    export const policy = Auth.heimdallEffect(makeHeimdall(), options);
    throw Error("never execute policy")`)
  app(`import { Groot } from "@groot/typescript-runtime"; import { policy as configured } from "./access.js";
    export const Application = Groot.application({access:configured})`)
  assert.equal(readProtectedAccess(root),true)
  assert.equal(readHeimdallAccess(root),true)
  put("src/bootstrap/access.ts",`import { Access as Auth } from "@groot/typescript-runtime";
    export const policy = Auth.heimdallWithBackend(backend, options);
    throw Error("never execute policy")`)
  app(`import { Groot } from "@groot/typescript-runtime"; import { policy as configured } from "./access.js";
    export const Application = Groot.application({access:configured})`)
  assert.equal(readProtectedAccess(root),true)
  assert.equal(readHeimdallAccess(root),true)
  app(`import { Groot } from "@groot/typescript-runtime"; const policy = {authenticate(){},authorize(){}};
    export const Application = Groot.application({access:policy})`)
  assert.equal(readProtectedAccess(root),true)
  assert.equal(readHeimdallAccess(root),false)
  app(`import { Groot } from "@groot/typescript-runtime"; export const Application = Groot.application({access:undefined})`)
  assert.equal(readProtectedAccess(root),false)
  assert.equal(readHeimdallAccess(root),false)
}))

test("rejects impostor or dynamically selected policies", () => fixture((root,put) => {
  const app = (body: string) => put("src/bootstrap/application.ts",body)
  for (const source of [
    `import { Groot } from "@groot/typescript-runtime"; const Access = {heimdall(){return {}}}; export const Application = Groot.application({access:Access.heimdall(client, options)})`,
    `import { Groot } from "@groot/typescript-runtime"; import { Access } from "./impostor.js"; export const Application = Groot.application({access:Access.heimdall(client, options)})`,
    `import { Groot, Access } from "@groot/typescript-runtime"; export const Application = Groot.application({access:Access.other(client, options)})`,
    `import { Groot, type Access } from "@groot/typescript-runtime"; export const Application = Groot.application({access:Access.heimdall(client, options)})`,
    `import { Groot, Access } from "@groot/typescript-runtime"; export let Application = Groot.application({access:Access.heimdall(client, options)})`,
    `import { Groot, Access } from "@groot/typescript-runtime"; export const Application = Groot.application({access:Access.heimdall(...args)})`,
    `import { Groot, Access } from "@groot/typescript-runtime"; export const Application = Groot.application({access:Access.heimdallEffect(client)})`,
    `import { Groot, Access } from "@groot/typescript-runtime"; export const Application = Groot.application({access:Access.heimdallEffect(client, options, extra)})`,
    `import { Groot, Access } from "@groot/typescript-runtime"; export const Application = Groot.application({access:Access.heimdallEffect(...args)})`,
    `import { Groot } from "@groot/typescript-runtime"; const Access = {heimdallEffect(){return {}}}; export const Application = Groot.application({access:Access.heimdallEffect(client, options)})`,
    `import { Groot } from "@groot/typescript-runtime"; export const Application = Groot.application({access:choosePolicy()})`,
    `import { Groot } from "@groot/typescript-runtime"; export const Application = Groot.application({access:{}, ...dynamic})`,
    `import { Groot } from "@groot/typescript-runtime"; export const Application = Groot.application({[dynamic]:{}})`,
  ]) { app(source); assert.throws(() => readProtectedAccess(root), /application access/,source); assert.throws(() => readHeimdallAccess(root),/application access/,source) }
  put("src/bootstrap/impostor.ts",`export const Access = {heimdall(){return {}}}`)
  app(`import { Groot } from "@groot/typescript-runtime"; import { Access } from "./impostor.js"; export const Application = Groot.application({access:Access.heimdall(client, options)})`)
  assert.throws(() => readProtectedAccess(root),/application access/)
  put("src/bootstrap/access.ts",`import { Access } from "@groot/typescript-runtime"; export let policy = Access.heimdall(client, options)`)
  app(`import { Groot } from "@groot/typescript-runtime"; import { policy } from "./access.js"; export const Application = Groot.application({access:policy})`)
  assert.throws(() => readProtectedAccess(root),/application access/)
}))


test("reads reviewed public grants and transport metadata without executing application code", () => fixture((root, put) => {
 put("src/bootstrap/application.ts", `import { Groot, Access } from "@groot/typescript-runtime"; export const Application = Groot.application({access:Access.heimdall(client, options)}); throw Error("private")`)
 put("src/bootstrap/heimdall.permissions.json", JSON.stringify({"operation:shop/public":"@public","operation:shop/private":"orders.read","operation:shop/dep":"@public"}))
 put("src/bootstrap/heimdall.transport.json", JSON.stringify({sessionCookie:{name:"sid",origins:["https://app.example"]},mcpResource:{resource:"https://api.example/mcp",authorizationServers:["https://id.example"],scopesSupported:["read"]},workspaceFromRequest:true}))
 assert.deepEqual(readHeimdallContractOptions(root), {publicOperations:["operation:shop/public","operation:shop/dep"],sessionCookieName:"sid",mcpResource:"https://api.example/mcp"})
 put("src/bootstrap/heimdall.permissions.json", '{"operation:shop/public":"@public","operation:shop/public":"orders.read"}')
 assert.throws(() => readHeimdallContractOptions(root), /invalid Heimdall/)
 put("src/bootstrap/heimdall.permissions.json", '{}')
 put("src/bootstrap/heimdall.transport.json", '{"sessionCookie":{"name":"sid","origins":["https://app.example"],"secret":"private"}}')
 assert.throws(() => readHeimdallContractOptions(root), /invalid Heimdall/)
}))

test("extracts distinct transport dependencies from generated syntax", () => fixture((root,put) => {
 put("src/bootstrap/composition.generated.ts", `import { run } from "@groot/typescript-runtime"; run(Effect.gen(function* () { return { operations: [
   { feature:"shop", name:"mixed", http:true, mcp:false, dependencies:["operation:shop/public"] },
   { feature:"shop", name:"mixed", http:false, mcp:true, dependencies:["operation:shop/private"] }
 ] } }))`)
 const entries = nativeOperationDependencies(root).get("operation:shop/mixed")!
 assert.deepEqual([...entries.get("http")!],["operation:shop/public"])
 assert.deepEqual([...entries.get("mcp")!],["operation:shop/private"])
}))
