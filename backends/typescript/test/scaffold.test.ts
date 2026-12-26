import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"

const scaffold = path.resolve(import.meta.dirname, "../src/scaffold.ts")
test("generates multiple services and protects existing edits", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-scaffold-"))
  const run = (cwd: string, ...args: string[]) => spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    assert.equal(run(project, "generate", "service", "payments/create").status, 0)
    const service = path.join(project, "src/modules/payments/app/create.ts")
    fs.writeFileSync(service, "// user implementation\n")
    assert.equal(run(project, "generate", "http", "payments/create").status, 0)
    assert.equal(run(project, "generate", "service", "payments/refund").status, 0)
    assert.equal(fs.readFileSync(service, "utf8"), "// user implementation\n")
    const module = path.join(project, "src/modules/payments/module.ts")
    assert.match(fs.readFileSync(module, "utf8"), /RefundService/)
    fs.appendFileSync(module, "// user edit\n")
    assert.notEqual(run(project, "generate", "mcp", "payments/create").status, 0)
    assert.match(fs.readFileSync(module, "utf8"), /user edit/)
    assert.equal(fs.readFileSync(path.join(project, ".npmrc"), "utf8"), "install-links=true\n")
  } finally { fs.rmSync(dir, { recursive: true, force: true }) }
})
