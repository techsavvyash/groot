import assert from "node:assert/strict"
import { test } from "node:test"
import ts from "typescript"
import { StaticTransportReader } from "../src/transport-schema.ts"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { model } from "../src/model-cli.ts"
import { inspect } from "../src/inspect.ts"

test("projects native standalone services and selected family without execution", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-model-"))
  try {
    const dir = path.join(root, "src/modules/payments"); fs.mkdirSync(dir, { recursive: true })
    fs.writeFileSync(path.join(dir, "module.ts"), `import { Groot, Config } from "@groot/typescript-runtime";
import { Creator } from "./ports/inbound/creator.js";
import { Store, RefundStore } from "./ports/outbound/store.js";
const Repository = Groot.family("repository").as(Store, RefundStore).providers(Groot.provide(Memory).named("memory"), Groot.provide(Postgres).named("postgres")).select(Config.selector(Settings, "backend", "payments.storage.provider"));
export const Module = Groot.module({name:"payments", services:Groot.services(Groot.provide(PaymentService).as(Creator), Repository)});`)
    const v1 = inspect(root)
    assert.deepEqual(v1.modules[0]?.providers.map(p => p.id), ["provider:payments/PaymentService"])
    const v2 = model(root)
    assert.equal(v2.families.length, 1)
    assert.deepEqual(v2.families[0]?.candidates, [{ name: "memory", providerId: "provider:payments/repository/memory" }, { name: "postgres", providerId: "provider:payments/repository/postgres" }])
    assert.equal(v2.families[0]?.selectorKey, "payments.storage.provider")
    assert.ok(v2.incomplete.includes("requirements"))
  } finally { fs.rmSync(root, { recursive: true, force: true }) }
})

test("uses the project TypeScript checker for Effect context requirements", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-model-types-"))
  try {
    fs.symlinkSync(path.resolve(import.meta.dirname, "../../../node_modules"), path.join(root, "node_modules"), "dir")
    fs.writeFileSync(path.join(root, "package.json"), JSON.stringify({ type: "module" }))
    fs.writeFileSync(path.join(root, "tsconfig.json"), JSON.stringify({ compilerOptions: { target: "ES2023", module: "NodeNext", strict: true, skipLibCheck: true }, include: ["src"] }))
    const dir = path.join(root, "src/modules/payments"); fs.mkdirSync(path.join(dir, "ports/outbound"), { recursive: true }); fs.mkdirSync(path.join(dir, "ports/inbound"), { recursive: true })
    fs.writeFileSync(path.join(dir, "ports/outbound/store.ts"), `import * as Context from "effect/Context"; export class Store extends Context.Service<Store, { value: string }>()("Store") {}`)
    fs.writeFileSync(path.join(dir, "ports/inbound/creator.ts"), `import * as Context from "effect/Context"; export class Creator extends Context.Service<Creator, { create(): string }>()("Creator") {}`)
    fs.writeFileSync(path.join(dir, "service.ts"), `import * as Effect from "effect/Effect"; import { Store } from "./ports/outbound/store.js"; export const PaymentService = Effect.gen(function*(){ const store = yield* Store; return { create: () => store.value } }); export const StoreService = Effect.succeed({value: "x"})`)
    fs.writeFileSync(path.join(dir, "module.ts"), `import { Groot } from "@groot/typescript-runtime"; import { Store } from "./ports/outbound/store.js"; import { Creator } from "./ports/inbound/creator.js"; import { PaymentService, StoreService } from "./service.js"; export const Module = Groot.module({name:"payments",services:Groot.services(Groot.provide(StoreService).as(Store),Groot.provide(PaymentService).as(Creator))})`)
    const result = model(root)
    assert.ok(result.requirements.some(r => r.consumerId === "provider:payments/PaymentService" && r.portId === "port:payments/outbound/Store"))
    assert.ok(result.bindings.some(b => b.targetId === "provider:payments/StoreService"))

    const moduleFile = path.join(dir, "module.ts")
    const serviceFile = path.join(dir, "service.ts")
    const original = fs.readFileSync(moduleFile, "utf8")
    fs.writeFileSync(moduleFile, original.replace("Groot.provide(StoreService).as(Store),", ""))
    const missing = model(root).diagnostics.find(issue => issue.rule === "groot.binding.unresolved")
    assert.deepEqual(missing?.chain, ["provider:payments/PaymentService", "port:payments/outbound/Store"])
    assert.equal((missing?.source as {file: string}).file, "src/modules/payments/service.ts")
    assert.ok((missing?.source as {column: number}).column > 0)

    fs.writeFileSync(moduleFile, original.replace("PaymentService, StoreService", "PaymentService, StoreService, AlternateStore").replace(
      "Groot.provide(StoreService).as(Store),",
      "Groot.provide(StoreService).as(Store),Groot.provide(AlternateStore).as(Store),",
    ))
    fs.appendFileSync(serviceFile, '; export const AlternateStore = Effect.succeed({value: "alternate"})')
    const ambiguous = model(root).diagnostics.find(issue => issue.rule === "groot.binding.ambiguous")
    assert.deepEqual(ambiguous?.chain, ["provider:payments/PaymentService", "port:payments/outbound/Store",
      "provider:payments/AlternateStore", "provider:payments/StoreService"])

    fs.writeFileSync(moduleFile, original)
    const service = fs.readFileSync(serviceFile, "utf8").replace('Effect.succeed({value: "x"})',
      'Effect.gen(function*(){ const creator = yield* Creator; return {value: creator.create()} })')
    fs.writeFileSync(serviceFile, 'import { Creator } from "./ports/inbound/creator.js"; ' + service)
    const cycle = model(root).diagnostics.find(issue => issue.rule === "groot.graph.cycle")
    assert.deepEqual(cycle?.chain, ["provider:payments/PaymentService", "provider:payments/StoreService"])
    assert.equal((cycle?.source as {file: string}).file, "src/modules/payments/service.ts")
    assert.ok((cycle?.source as {column: number}).column > 0)

    fs.mkdirSync(path.join(dir, "errors"))
    fs.writeFileSync(path.join(dir, "errors", "invalid.ts"),
      'import { TaggedError as Failure } from "effect/Schema"; export class Invalid extends Failure<Invalid>()("Invalid", {}) {}')
    assert.throws(() => model(root), /GRT502 .*errors\/invalid\.ts:1:.*Bind this exported tagged error/)
    fs.writeFileSync(path.join(dir, "errors.ts"),
      'import { Fault } from "@groot/typescript-runtime"; export const Errors = Fault.catalog([{tag:"Invalid",code:"payments.invalid",category:"invalid",status:400,message:"Invalid payment"}]);')
    assert.equal(model(root).errors[0]?.code, "payments.invalid")
  } finally { fs.rmSync(root, { recursive: true, force: true }) }
})

test("extracts native error catalog without execution", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-errors-model-"))
  try {
    const dir = path.join(root, "src/modules/payments"); fs.mkdirSync(dir, { recursive: true })
    fs.writeFileSync(path.join(dir, "module.ts"), `import { Groot } from "@groot/typescript-runtime"; export const Module = Groot.module({name:"payments",services:Groot.services()});`)
    fs.writeFileSync(path.join(dir, "errors.ts"), `import { Fault } from "@groot/typescript-runtime"; export const Errors = Fault.catalog([{tag:"BadPayment",code:"payments.bad_payment",category:"invalid",message:"Bad payment",status:400}]);`)
    const result = model(root)
    assert.equal(result.errors[0]?.id, "error:payments/BadPayment")
    assert.equal(result.errors[0]?.code, "payments.bad_payment")
    fs.writeFileSync(path.join(dir, "errors.ts"), `import { Fault } from "@groot/typescript-runtime"; export const Errors = Fault.catalog([{tag:"Limit",code:"payments.limit",category:"conflict",message:"Limit reached",status:409,details:{limit:"integer"}}]);`)
    const limit = model(root).errors[0]!
    assert.equal(limit.status, 409)
    assert.deepEqual(limit.details, {limit:"integer"})
    fs.writeFileSync(path.join(dir, "errors.ts"), `import { Fault } from "@groot/typescript-runtime"; export const Errors = Fault.catalog([{tag:"Limit",code:"payments.limit",category:"conflict",message:"Limit reached",status:409,details:{limit:"object"}}]);`)
    assert.throws(() => model(root), /invalid fault detail/)

  } finally { fs.rmSync(root, { recursive: true, force: true }) }
})

test("projects port methods, module links and actual generated wire payload shapes", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-rich-model-"))
  try {
    fs.symlinkSync(path.resolve(import.meta.dirname, "../../../node_modules"), path.join(root, "node_modules"), "dir")
    fs.writeFileSync(path.join(root, "package.json"), '{"type":"module"}')
    fs.writeFileSync(path.join(root, "tsconfig.json"), JSON.stringify({compilerOptions:{target:"ES2023", module:"NodeNext", strict:true, skipLibCheck:true}, include:["src"]}))
    const put = (file: string, data: string) => {
      const target=path.join(root,"src",file)
      fs.mkdirSync(path.dirname(target),{recursive:true})
      fs.writeFileSync(target,data)
    }
    put("modules/rates/module.ts", 'import { Groot } from "@groot/typescript-runtime"; export const Rates = Groot.module({name:"rates", services:Groot.services()})')
    put("modules/shipping/ports/inbound/quote.ts", 'import * as Context from "effect/Context"; import * as Effect from "effect/Effect"; export class Quote extends Context.Service<Quote,{ execute(input: { value: string }): Effect.Effect<string> }>()("Quote") {}')
    put("modules/shipping/module.ts", 'import { Groot as G } from "@groot/typescript-runtime"; import {Rates as Dependency} from "../rates/module.js"; import {Quote} from "./ports/inbound/quote.js"; const Service = {}; export const Shipping = G.module({name:"shipping", imports:[Dependency], exports:[Quote], services:G.services(G.provide(Service).as(Quote))})')
    put("index.ts", 'import {run} from "@groot/typescript-runtime"; import {Quote} from "./modules/shipping/ports/inbound/quote.js"; run({ operations:[{feature:"shipping",name:"private",http:false && options.http,mcp:false && options.mcp,execute:()=>Quote}, {feature:"shipping",name:"quote",http:true,mcp:true,execute:()=>Quote}] })')
    const result=model(root)
    assert.deepEqual(result.operations.map(operation => operation.id), ["operation:shipping/quote"])
    const module=result.modules.find(item=>item.id==="module:shipping")
    assert.deepEqual(module?.imports,["module:rates"])
    assert.deepEqual(module?.exports,["port:shipping/inbound/Quote"])
    const port=result.ports.find(item=>item.id==="port:shipping/inbound/Quote")
    assert.ok(Array.isArray(port?.methods))
    assert.equal(port.methods[0]?.name,"execute")
    assert.equal(port.methods[0]?.outputs.length,1)
    for (const registration of [...result.routes,...result.tools]) {
      const input=result.types.find(type=>type.id===registration.inputTypeId)
      const output=result.types.find(type=>type.id===registration.outputTypeId)
      assert.deepEqual((input?.fields as {name:string}[])?.map(field=>field.name),["value"])
      assert.deepEqual((output?.fields as {name:string}[])?.map(field=>field.name),["result"])
    }
    const beforeIDs=result.types.map(type=>type.id)
    const portFile=path.join(root,"src/modules/shipping/ports/inbound/quote.ts")
    fs.writeFileSync(portFile,"\n\n// Whitespace and comments move declarations.\n"+fs.readFileSync(portFile,"utf8"))
    assert.deepEqual(model(root).types.map(type=>type.id),beforeIDs)

    assert.equal(result.routes.length,1)
    assert.equal(result.tools.length,1)
  } finally {fs.rmSync(root,{recursive:true,force:true})}
})

test("shares the canonical project program with contract projection through a root alias", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-model-program-"))
  const alias = root + "-alias"
  try {
    fs.mkdirSync(path.join(root, "src/modules"), { recursive: true })
    fs.writeFileSync(path.join(root, "tsconfig.json"), JSON.stringify({ compilerOptions: { module: "NodeNext", target: "ESNext" }, include: ["src"] }))
    fs.writeFileSync(path.join(root, "src/index.ts"), "export {}\n")
    const handler = path.join(root, "src/modules/shipping/adapters/inbound/http/quote.ts")
    fs.mkdirSync(path.dirname(handler), { recursive: true })
    fs.writeFileSync(handler, `import { Schema } from "effect"
export const Input = Schema.String
export const Output = Schema.String
export const Metadata = { path: "/quote" } as const
export const handle = () => undefined
`)
    fs.symlinkSync(root, alias, "dir")
    const canonical = fs.realpathSync(root)
    const config = ts.readConfigFile(path.join(canonical, "tsconfig.json"), ts.sys.readFile)
    const parsed = ts.parseJsonConfigFileContent(config.config, ts.sys, canonical)
    const program = ts.createProgram(parsed.fileNames, { ...parsed.options, noEmit: true })
    const reader = new StaticTransportReader(alias)
    model(alias, program, reader)
    assert.equal((reader as unknown as { program: ts.Program }).program, program)
    assert.equal(reader.read("shipping", "quote", "http")?.metadata.path, "/quote")
    assert.equal((reader as unknown as { program: ts.Program }).program, program)
  } finally {
    fs.rmSync(alias, { force: true })
    fs.rmSync(root, { recursive: true, force: true })
  }
})
