import assert from "node:assert/strict"
import { test } from "node:test"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { inspect } from "../src/inspect.ts"

const fixture = path.resolve(import.meta.dirname, "fixtures/payments")
test("extracts a portable graph without executing declarations", () => {
  assert.deepEqual(inspect(fixture), { irVersion: "1.0", language: "typescript", modules: [{
    id: "module:payments", providers: [{ id: "provider:payments/PaymentService", constructor: "PaymentService", scope: "application", ports: ["port:payments/inbound/PaymentCreator", "port:payments/inbound/PaymentRefunder"], source: { file: "internal/payments/module.ts", line: 7 } }]
  }] })
})
test("resolves split declarations and rejects duplicate ports", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-ts-"))
  try {
    const file = path.join(dir, "module.ts")
    fs.writeFileSync(file, `import { Groot } from "@groot/typescript-runtime"; import { Port } from "./inbound.ts"; const provider = Groot.provide(Service).as(Port); const list = Groot.services(provider); const m = Groot.module({name: "feature", services: list});`)
    assert.equal(inspect(dir).modules[0]?.providers[0]?.id, "provider:feature/Service")
    fs.writeFileSync(file, `import { Groot } from "@groot/typescript-runtime"; import { Port } from "./inbound.ts"; const m = Groot.module({name: "feature", services: Groot.services(Groot.provide(Service).as(Port, Port))});`)
    assert.throws(() => inspect(dir), /ambiguous ID/)
  } finally { fs.rmSync(dir, { recursive: true, force: true }) }
})

test("ignores pinned runtime and live copies during module discovery", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-inspect-"))
  try {
    for (const destination of ["", ".groot/tmp/staging/candidate", ".groot/runtime", ".GROOT/tmp/another"]) {
      fs.cpSync(fixture, path.join(root, destination), { recursive: true })
    }
    assert.deepEqual(inspect(root), inspect(fixture))
  } finally { fs.rmSync(root, { recursive: true, force: true }) }
})
