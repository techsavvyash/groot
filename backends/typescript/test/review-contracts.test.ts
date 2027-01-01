import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"
import ts from "typescript"
import { projectProgram } from "../src/project-program.ts"

const backend = path.resolve(import.meta.dirname, "../src/protocol-cli.ts")
const example = path.resolve(import.meta.dirname, "../../../examples/books-ts")

test("sharing a compiler program requires matching files and compiler options", () => {
  const parsed: ts.ParsedCommandLine = {
    options: { noLib: true, types: [], strict: true },
    fileNames: ["a.ts", "b.ts"],
    errors: [],
  }
  const first = projectProgram(parsed)
  assert.equal(projectProgram({ ...parsed, fileNames: ["b.ts", "a.ts"] }, first), first)
  assert.notEqual(projectProgram({ ...parsed, fileNames: ["a.ts", "c.ts"] }, first), first)
  assert.notEqual(projectProgram({ ...parsed, options: { ...parsed.options, strict: false } }, first), first)
  assert.notEqual(projectProgram(parsed), first)
})

test("combined review matches standalone gates and never reuses stale evidence", { timeout: 90000 }, () => {
  const parent = fs.mkdtempSync(path.join(os.tmpdir(), "groot-review-"))
  const project = path.join(parent, "books")
  try {
    fs.cpSync(example, project, { recursive: true, filter: source => !["node_modules", "dist", "tmp", "runtime"].includes(path.basename(source)) })
    // A clean framework checkout has just the workspace installation.
    fs.symlinkSync(path.resolve(import.meta.dirname, "../../../node_modules"), path.join(project, "node_modules"), "dir")
    const request = (operation: string, root = project) => {
      const child = spawnSync(process.execPath, [backend, "request", operation, root], { cwd: parent, encoding: "utf8", maxBuffer: 32 * 1024 * 1024 })
      assert.equal(child.status, 0, child.stderr)
      return JSON.parse(child.stdout) as { error?: string; payload?: string }
    }
    const review = request("review-contracts", "books")
    assert.equal(review.error, undefined)
    const combined = JSON.parse(review.payload!)
    assert.equal(combined.wiringChecked, true)
    for (const [key, op] of [["model", "model"], ["diagnostics", "check"], ["contracts", "contracts"]] as const) {
      const standalone = request(op)
      assert.equal(standalone.error, undefined)
      assert.deepEqual(combined[key], JSON.parse(standalone.payload!))
    }
    const probe = path.join(project, "src/modules/invoices/domain/fresh-probe.ts")
    fs.writeFileSync(probe, 'import * as fs from "node:fs"; export const read = fs.readFileSync\n')
    const fresh = request("review-contracts")
    assert.equal(fresh.error, undefined)
    const issues = JSON.parse(fresh.payload!).diagnostics as { rule: string; file: string }[]
    assert.ok(issues.some(issue => issue.rule === "GRT101" && issue.file.endsWith("fresh-probe.ts")))
    fs.appendFileSync(path.join(project, "src/bootstrap/composition.generated.ts"), "// stale edit\n")
    const stale = request("review-contracts")
    assert.match(stale.error ?? "", /stale|modified/)
    assert.equal(stale.payload, undefined)
  } finally { fs.rmSync(parent, { recursive: true, force: true }) }
})
