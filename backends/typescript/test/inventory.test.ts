import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"
import { model } from "../src/model-cli.ts"

test("native inventories require the active entry point, working imports and matching registrations", (t) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-inventory-"))
  t.after(() => fs.rmSync(root, { recursive: true, force: true }))
  const workspace = path.resolve(import.meta.dirname, "../../..")
  const books = path.join(workspace, "examples/books/typescript")
  for (const item of ["src", "tsconfig.json", "package.json", "groot.yaml"]) {
    fs.cpSync(path.join(books, item), path.join(root, item), { recursive: true })
  }
  fs.symlinkSync(path.join(workspace, "node_modules"), path.join(root, "node_modules"), "dir")
  const baseline = model(root)
  assert.deepEqual(baseline.incomplete, [])
  assert.deepEqual(baseline.diagnostics, [])
  assert.equal(baseline.operations.length, 3)
  assert.equal(baseline.routes.length, 2)
  assert.equal(baseline.tools.length, 1)
  const http = "src/modules/invoices/adapters/inbound/http"
  const mcp = "src/modules/invoices/adapters/inbound/mcp/registrations.ts"
  const registrations = fs.readFileSync(path.join(root, mcp), "utf8")
  const mutations: [string, string | undefined, string[]][] = [
    ["src/index.ts", undefined, ["hosts", "operations", "routes", "tools"]],
    [
      "src/index.ts",
      "export async function unused() { await import('./bootstrap/composition.generated.js') }",
      ["operations"],
    ],
    [`${http}/invoices.controller.ts`, undefined, ["routes", "types"]],
    [mcp, registrations.replace(',"PlanSplitter"', ""), ["operations", "requirements", "bindings"]],
    [
      `${http}/registrations.ts`,
      "export const Registrations = [] as const",
      ["operations", "routes", "bindings"],
    ],
    [
      "src/modules/invoices/ports/inbound/preview.ts",
      undefined,
      ["ports", "requirements", "bindings", "types"],
    ],
    ["tsconfig.json", undefined, ["ports", "providers", "operations", "bindings"]],
    ["groot.yaml", undefined, ["modules", "operations"]],
  ]
  for (const [file, content, incomplete] of mutations) {
    const target = path.join(root, file)
    const original = fs.readFileSync(target)
    if (content === undefined) fs.unlinkSync(target)
    else fs.writeFileSync(target, content)
    const result = model(root)
    for (const section of incomplete) {
      assert(result.incomplete.includes(section), `${file} was changed but ${section} still appears complete`)
    }
    fs.writeFileSync(target, original)
  }
  const handler = path.join(root, http, "list-plans.ts")
  const renamed = path.join(root, http, "all-plans.ts")
  const composition = path.join(root, "src/bootstrap/composition.generated.ts")
  const source = fs.readFileSync(composition, "utf8")
  fs.renameSync(handler, renamed)
  fs.writeFileSync(composition, source.replaceAll("/http/list-plans.js", "/http/all-plans.js"))
  assert.throws(() => model(root), /Missing typed http contract.*list-plans\.ts/)
  fs.renameSync(renamed, handler)
  fs.writeFileSync(composition, source)

  const inbound = path.join(root, "src/modules/invoices/ports/inbound")
  const duplicate = path.join(inbound, "another.ts")
  const preview = fs.readFileSync(path.join(inbound, "preview.ts"), "utf8")
  fs.writeFileSync(
    duplicate,
    preview.replace("invoices/Preview", "other/Preview").replace("calculate", "other"),
  )
  assert.throws(() => model(root), /Duplicate native port identity port:invoices\/inbound\/Preview/)
  fs.unlinkSync(duplicate)

  const moduleFile = path.join(root, "src/modules/invoices/module.ts")
  const moduleSource = fs.readFileSync(moduleFile, "utf8")
  fs.writeFileSync(
    moduleFile,
    'import { Preview } from "./ports/inbound/preview.js"\n' +
      moduleSource.replace("services: Services", "services: Services, exports: ([Preview] as const)"),
  )
  const boundary = model(root)
  assert.deepEqual(boundary.modules[0]!.exports, ["port:invoices/inbound/Preview"])
  assert.deepEqual(boundary.incomplete, [])
  fs.writeFileSync(path.join(root, "groot.yaml"), "name: different\n")
  assert.throws(() => model(root), /application name disagrees/)
})

test("backend modules can be imported by a tool reading its program from stdin", () => {
  const child = spawnSync(process.execPath, ["--input-type=module", "-"], {
    cwd: path.resolve(import.meta.dirname, "../src"),
    encoding: "utf8",
    input: ["check", "config", "contracts", "model"].map((name) => `import "./${name}-cli.ts"`).join("\n"),
  })
  assert.equal(child.status, 0, child.stderr)
  assert.equal(child.stdout, "")
})
