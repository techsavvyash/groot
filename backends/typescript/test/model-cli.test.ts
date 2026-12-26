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
