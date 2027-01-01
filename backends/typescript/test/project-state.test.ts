import assert from "node:assert/strict"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"
import { openState } from "../src/project-state.ts"

const rejectLegacyWrite = () => assert.fail("unexpected split metadata")

test("saving a section preserves ownership and rejects stale writers", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-state-"))
  try {
    const original = openState(root)
    original.set("operations", [])
    original.generatedFiles["src/settings.ts"] = "d".repeat(64)
    original.save(rejectLegacyWrite)
    const first = openState(root), stale = openState(root)
    first.set("errors", [{ message: "<limit> & units" }])
    first.save(rejectLegacyWrite)
    stale.set("bindings", [])
    assert.throws(() => stale.save(rejectLegacyWrite), /changed during generation/)
    assert.deepEqual(fs.readdirSync(root), [".groot"])
    assert.deepEqual(fs.readdirSync(path.join(root, ".groot")), ["state.json"])
    assert.deepEqual(openState(root).read("errors"), [{ message: "<limit> & units" }])
    assert.deepEqual(openState(root).generatedFiles, original.generatedFiles)
    const file = path.join(root, ".groot/state.json")
    const before = fs.readFileSync(file, "utf8")
    fs.writeFileSync(file, before.replace("units", "count"))
    assert.throws(() => openState(root), /generated file modified.*errors/)
    fs.writeFileSync(file, before)
    fs.writeFileSync(path.join(root, ".groot.json"), "[]\n")
    assert.throws(() => openState(root), /mixed generator state/)
  } finally { fs.rmSync(root, { recursive: true, force: true }) }
})

test("generator state does not follow symlinks or claim files outside source", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-state-"))
  try {
    const state = openState(root)
    state.set("operations", [])
    state.generatedFiles["src/module.ts"] = "d".repeat(64)
    state.save(rejectLegacyWrite)
    const file = path.join(root, ".groot/state.json")
    const before = fs.readFileSync(file, "utf8")
    for (const invalid of ["../other", "src/../other", "src//module.ts", ".groot/state.json"]) {
      fs.writeFileSync(file, before.replace("src/module.ts", invalid))
      assert.throws(() => openState(root), /invalid .groot\/state.json/)
    }
    fs.writeFileSync(file, before)
    fs.symlinkSync("..", path.join(root, ".groot/tmp"), "dir")
    state.set("operations", [{ name: "shipping" }])
    assert.throws(() => state.save(rejectLegacyWrite), /directory/)
    assert.equal(fs.readFileSync(file, "utf8"), before)
    fs.renameSync(file, path.join(root, "preserve.json"))
    fs.symlinkSync("../preserve.json", file)
    assert.throws(() => openState(root), /regular generator file/)
  } finally { fs.rmSync(root, { recursive: true, force: true }) }
})
