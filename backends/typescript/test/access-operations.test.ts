import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"

const example = path.resolve(import.meta.dirname,"../../../examples/books/typescript")
const protocol = path.resolve(import.meta.dirname,"../src/protocol-cli.ts")

test("access inventory matches actual composed roots and dependencies and fails closed", {timeout:120000}, () => {
  const scratch = fs.mkdtempSync(path.join(os.tmpdir(),"groot-access-inventory-"))
  try {
    const root = path.join(scratch,"books")
    fs.cpSync(example,root,{recursive:true,filter:source=>!["node_modules","dist",".groot"].includes(path.basename(source))})
    // A fresh checkout installs the workspaces, including the runtime under test.
    fs.symlinkSync(path.resolve(import.meta.dirname,"../../../node_modules"),path.join(root,"node_modules"),"dir")
    const request = (operation = "access-operations") => {
      const result = spawnSync(process.execPath,[protocol,"request",operation,root],{encoding:"utf8",maxBuffer:4*1024*1024})
      assert.equal(result.status,0,result.stderr)
      return JSON.parse(result.stdout) as {error?:string;payload?:string}
    }
    const original = request()
    assert.equal(original.error,undefined)
    assert.deepEqual(JSON.parse(original.payload!),[
      "operation:invoices/list-plans", "operation:invoices/plan-lister", "operation:invoices/plan-splitter",
      "operation:invoices/preview", "operation:invoices/preview-plan",
    ])
    assert.match(request("heimdall-operations").error ?? "",/Heimdall/)

    const app = path.join(root,"src/bootstrap/application.ts")
    const originalApp = fs.readFileSync(app,"utf8")
    fs.writeFileSync(path.join(root,"src/bootstrap/access.ts"),`export const policy = { authenticate: () => { throw new Error("PRIVATE_POLICY_CANARY") }, authorize: () => { throw new Error("PRIVATE_POLICY_CANARY") } }; throw new Error("PRIVATE_POLICY_CANARY")`)
    fs.writeFileSync(app,`import { policy } from "./access.js"\n` + originalApp.replace("transports: Transports", "transports: Transports, access: policy"))
    const protectedApp = request()
    assert.equal(protectedApp.error,undefined)
    assert.equal(protectedApp.payload,original.payload)
    assert.match(request("heimdall-operations").error ?? "",/Heimdall/)

    // Static discovery must never evaluate the trusted factory declaration.
    fs.writeFileSync(path.join(root,"src/bootstrap/access.ts"),`
      import { Access as Auth } from "@groot/typescript-runtime"
      export const policy = Auth.heimdallWithBackend({
        authenticate: async () => { throw new Error("unreachable") },
        tenant: () => ({ require: async () => {} }),
      }, { clientId: "web", workspace: "north", permissions: {} })
      throw new Error("PRIVATE_POLICY_CANARY")
    `)
    const heimdall = request("heimdall-operations")
    assert.equal(heimdall.error,undefined)
    assert.equal(heimdall.payload,original.payload)

    const transports = path.join(root,"src/bootstrap/transports.ts")
    const originalTransports = fs.readFileSync(transports,"utf8")
    const protectedTransports = originalTransports.replace("Groot, Http, Mcp", "Groot, Http, Mcp, Custom as Extension")
      .replace("export const Transports", `
        const handler = (() => { throw new Error("PRIVATE_MOUNT_CANARY") })()
        const routes = [{
          method: "POST", path: "/events", operation: "operation:events/publish",
          dependencies: ["operation:events/resolve", "operation:invoices/preview"], handler,
        }] as const
        export const Transports`)
      .replace("Mcp.transport([...Registrations_invoices_mcp])", `Mcp.transport([...Registrations_invoices_mcp]),
        Extension.authorized("events", routes),
        Extension.authorized("files", [{
          method: "GET", path: "/events/{id}", operation: "operation:files/show", handler,
        }])`)
    fs.writeFileSync(transports,protectedTransports)
    const custom = request("heimdall-operations")
    assert.equal(custom.error,undefined)
    assert.deepEqual(JSON.parse(custom.payload!),[
      "operation:events/publish", "operation:events/resolve", "operation:files/show",
      ...JSON.parse(original.payload!),
    ])
    for (const declaration of [
      protectedTransports.replace('operation: "operation:events/publish"', 'operation: dynamicOperation()'),
      protectedTransports.replace('dependencies: ["operation:events/resolve", "operation:invoices/preview"]', 'dependencies: readDependencies()'),
      protectedTransports.replace('Extension.authorized("events", routes)', 'Extension.authorized("events", [...routes])'),
      protectedTransports.replace('export const Transports', 'const mutableAlias = routes; export const Transports'),
      protectedTransports.replace('path: "/events"', 'path: "/healthz"'),
    ]) {
      fs.writeFileSync(transports,declaration)
      const rejected = request("heimdall-operations")
      assert.match(rejected.error ?? "",/cannot safely determine native access operations/)
      assert.equal(rejected.payload,undefined)
      assert.doesNotMatch(rejected.error!,/PRIVATE_MOUNT_CANARY/)
    }
    fs.writeFileSync(app,originalApp)

    fs.writeFileSync(transports,originalTransports.replace("Groot, Http, Mcp", "Groot, Http, Mcp, Custom").replace("Mcp.transport([...Registrations_invoices_mcp])", 'Mcp.transport([...Registrations_invoices_mcp]), Custom.transport("external", customLayer)'))
    assert.match(request().error ?? "",/cannot safely determine native access operations/)
    fs.writeFileSync(transports,originalTransports.replace("Http.transport([...Registrations_invoices_http])", "Http.transport(dynamicRegistrations)") + '\nconst PRIVATE_SOURCE_CANARY = "do-not-report"\n')
    const dynamic = request()
    assert.ok(dynamic.error)
    assert.equal(dynamic.payload,undefined)
    assert.doesNotMatch(dynamic.error!,/PRIVATE_SOURCE_CANARY|do-not-report/)
    fs.writeFileSync(transports,originalTransports)

    const composition = path.join(root,"src/bootstrap/composition.generated.ts")
    const originalComposition = fs.readFileSync(composition,"utf8")
    fs.appendFileSync(composition,"// stale wiring\n")
    const stale = request()
    assert.ok(stale.error)
    assert.equal(stale.payload,undefined)
    fs.writeFileSync(composition,originalComposition)

    for (const transport of ["http", "mcp"]) {
      fs.writeFileSync(path.join(root,"src/modules/invoices/adapters/inbound",transport,"registrations.ts"),"export const Registrations = [] as const\n")
    }
    const wire = spawnSync(process.execPath,[path.resolve(import.meta.dirname,"../src/scaffold.ts"),"wire"],{cwd:root,encoding:"utf8"})
    assert.equal(wire.status,0,wire.stderr)
    const empty = request()
    assert.equal(empty.error,undefined)
    assert.deepEqual(JSON.parse(empty.payload!),[])
  } finally { fs.rmSync(scratch,{recursive:true,force:true}) }
})
