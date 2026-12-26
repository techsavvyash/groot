import assert from "node:assert/strict"
import { test } from "node:test"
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
  } finally { fs.rmSync(root, { recursive: true, force: true }) }
})
