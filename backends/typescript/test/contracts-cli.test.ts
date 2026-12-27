import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"
import { contracts, wiringDiagnostic, requiresFiniteSchemas } from "../src/contracts-cli.ts"

const scaffold = path.resolve(import.meta.dirname, "../src/scaffold.ts")
test("exports generated contracts without executing project code and rejects stale registration", async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-contract-"))
  const run = (cwd: string, ...args: string[]) =>
    spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const root = path.join(dir, "demo")
    assert.equal(run(root, "generate", "service", "shipping/quote").status, 0)
    assert.equal(run(root, "generate", "http", "shipping/quote").status, 0)
    assert.equal(run(root, "generate", "mcp", "shipping/quote").status, 0)
    const config = path.join(root, "src/modules/shipping/config.ts")
    fs.writeFileSync(
      config,
      `import { Config } from "@groot/typescript-runtime"; throw new Error("project code executed"); export const Settings = Config.group("shipping", {
        prefix: Config.string("prefix", {default: "/custom"}),
        toolName: Config.string("tool_name", {default: "custom_quote"}),
        credential: Config.secret("credential", {required: true})
      });`,
    )
    const install = spawnSync("npm", ["install", "--ignore-scripts"], {
      cwd: root,
      encoding: "utf8",
    })
    assert.equal(install.status, 0, install.stderr)
    assert.equal(run(root, "wire").status, 0)
    const result = await contracts(root)
    assert.ok(result.openapi.paths["/v1/shipping/quote"])
    assert.deepEqual(
      result.tools.tools.map((tool) => tool.name),
      ["shipping_quote"],
    )
    const fault = run(root, "generate", "error", "shipping/invalid-order", "--kind", "invalid")
    assert.equal(fault.status, 0, fault.stderr)
    const limit = run(root, "generate", "error", "shipping/limit", "--kind", "conflict", "--detail", "limit:integer")
    assert.equal(limit.status, 0, limit.stderr)
    for (const transport of ["http", "mcp"] as const) {
      const registration = run(root, "generate", transport, "shipping/estimate", "--uses", "Quote")
      assert.equal(registration.status, 0, registration.stderr)
    }
    for (const transport of ["http", "mcp"] as const) {
      const directory = path.join(root, "src/modules/shipping/adapters/inbound", transport)
      fs.mkdirSync(directory, { recursive: true })
      const metadata = transport === "http" ? '{path:{concat:[{config:"shipping.prefix"},"/quotes"]},summary:"Custom quote",declaredErrors:["shipping.invalid_order","shipping.limit"]}' : '{toolName:{config:"shipping.tool_name"},summary:"Custom quote",declaredErrors:["shipping.invalid_order","shipping.limit"]}'
      fs.writeFileSync(path.join(directory,"estimate.ts"), `
        import { Effect, Schema } from "effect"
        const Code = Schema.String.pipe(Schema.check(Schema.isMinLength(3)))
        export const Input = Schema.Struct({ code: Code, items: Schema.optionalKey(Schema.Array(Schema.Finite)) })
        export const Output = Schema.Struct({ accepted: Schema.Boolean })
        export const Metadata = ${metadata} as const
        export const declaredErrors = [] as const
        export const handle = (_service: unknown, _input: typeof Input.Type): Effect.Effect<typeof Output.Type> => { throw new Error("project handler executed") }
      `)
    }
    assert.equal(run(root,"wire").status,0)
    const custom=await contracts(root)
    assert.ok(custom.openapi.paths["/v1/shipping/quote"])
    const operation=custom.openapi.paths["/custom/quotes"] as {
      post:{"x-groot-errors"?: unknown; requestBody:{content:{"application/json":{schema:unknown}}}}
    }
    assert.match(JSON.stringify(operation.post.requestBody.content["application/json"].schema),/minLength/)
    assert.deepEqual(custom.tools.tools.map(tool=>tool.name),["custom_quote", "shipping_quote"])
    const richTool = custom.tools.tools.find(tool=>tool.name==="custom_quote")
    assert.match(JSON.stringify(richTool?.inputSchema),/minLength/)
    assert.match(JSON.stringify(richTool?.outputSchema),/accepted/)
    assert.match(JSON.stringify(operation.post["x-groot-errors"]),/shipping.invalid_order/)
    assert.match(JSON.stringify(richTool),/"groot.dev\/errors".*shipping.invalid_order/)
    assert.match(JSON.stringify(operation.post["x-groot-errors"]), /"code":"shipping.limit".*"status":409.*"details":\{"limit":"integer"\}/)
    assert.match(JSON.stringify(richTool), /"code":"shipping.limit".*"status":409.*"details":\{"limit":"integer"\}/)
    const limitResponse = (custom.openapi.paths["/custom/quotes"] as any).post.responses["409"].content["application/json"].schema
    const limitSchema = limitResponse.oneOf.find((entry: any) => entry.properties?.code?.const === "shipping.limit")
    assert.deepEqual(limitSchema.required,["code","message","details"])
    assert.deepEqual(limitSchema.properties.details,{type:"object",additionalProperties:false,required:["limit"],properties:{limit:{type:"integer"}}})
    assert.deepEqual(limitResponse.oneOf[0].allOf[1].not.properties.code.enum,["shipping.limit"])
    const installedRuntime = path.join(root, "node_modules/@groot/typescript-runtime/dist/index.js")
    assert.ok(fs.realpathSync(installedRuntime).startsWith(fs.realpathSync(root) + path.sep), "fixture must not edit a shared runtime")
    const runtimeSource = fs.readFileSync(installedRuntime, "utf8")
    const oldRuntime = runtimeSource.replace(", supportsFiniteSchemas", "")
    assert.notEqual(oldRuntime, runtimeSource)
    try {
      fs.writeFileSync(installedRuntime, oldRuntime)
      const oldExport = spawnSync(process.execPath, [path.resolve(import.meta.dirname,"../src/contracts-cli.ts"), root], {encoding:"utf8"})
      assert.notEqual(oldExport.status, 0)
      assert.match(oldExport.stderr, /finite typed contracts; run groot runtime update and npm ci/)
    } finally { fs.writeFileSync(installedRuntime, runtimeSource) }

    fs.mkdirSync(path.join(root, "config"), { recursive: true })
    fs.writeFileSync(path.join(root, "config/staging.yaml"), "shipping: {prefix: /staging, tool_name: staging_quote}\n")
    const selected = await contracts(root, "staging")
    assert.ok(selected.openapi.paths["/staging/quotes"])
    assert.deepEqual(selected.tools.tools.map(tool => tool.name), ["staging_quote", "shipping_quote"])
    assert.ok(!JSON.stringify(selected).includes("credential"))
    const catalog = path.join(root,"src/modules/shipping/errors.ts")
    const definitions = fs.readFileSync(catalog, "utf8")
    fs.writeFileSync(catalog, definitions.replace("shipping.invalid_order","shipping.other"))
    await assert.rejects(contracts(root), /unsupported or stale|absent from its module catalog/)
    fs.writeFileSync(catalog, definitions)
    fs.appendFileSync(path.join(root, "src/bootstrap/composition.generated.ts"), "// stale\n")
    await assert.rejects(contracts(root), /stale/)
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})


test("sanitizes wire diagnostics without losing source location", () => {
  assert.equal(wiringDiagnostic("src/modules/shop/app/quote.ts:12:4: TypeScript TS2322; private TOKEN detail"), "src/modules/shop/app/quote.ts:12:4: TypeScript TS2322")
  assert.equal(wiringDiagnostic("stale wiring: src/bootstrap/composition.generated.ts; run groot wire"), "stale wiring: src/bootstrap/composition.generated.ts")
  for (const input of ["private TOKEN", "../private.ts:1:2: TypeScript TS2322; private", "/private.ts:1:2: TypeScript TS2322; private", "src/quote.ts:1:2: TypeScript TS2322 private"]) assert.equal(wiringDiagnostic(input), undefined)
})


test("recognizes finite schemas through nested named definitions", () => {
  assert.equal(requiresFiniteSchemas({kind:"record",fields:[{node:{kind:"ref",name:"Count"}}]}),false)
  assert.equal(requiresFiniteSchemas({Count:{kind:"array",element:{kind:"number",finite:true}}}),true)
  assert.equal(requiresFiniteSchemas({kind:"number"}),false)
})
