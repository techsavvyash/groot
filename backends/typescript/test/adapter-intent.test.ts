import assert from "node:assert/strict"
import { execFileSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"

const script = path.resolve(import.meta.dirname, "../src/adapter-intent.ts")

test("inferred constructors must be imported from the candidate adapter", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-adapter-"))
  const feature = path.join(root, "src/modules/sales")
  const site = "src/modules/sales/services.ts"
  try {
    fs.mkdirSync(path.join(feature, "adapters/outbound"), { recursive: true })
    fs.writeFileSync(path.join(feature, "adapters/outbound/memory.ts"),
      'import * as Effect from "effect/Effect"\nexport const Memory = Effect.succeed({ counts: () => Effect.succeed([1]) })\n')
    const check = (declaration: string) => {
      fs.writeFileSync(path.join(root, site), declaration)
      return JSON.parse(execFileSync(process.execPath,
        [script, root, "sales", "memory", site, "Create"], { encoding: "utf8" }))
    }
    assert.deepEqual(check('import { Memory as Create } from "./adapters/outbound/memory.js"'),
      { ports: [], postgres: false, bound: true })
    for (const source of [
      'import { Memory as Create } from "./adapters/outbound/other.js"',
      'import { Other as Create } from "./adapters/outbound/memory.js"',
      'import { Memory } from "./adapters/outbound/memory.js"',
      'import type { Memory as Create } from "./adapters/outbound/memory.js"',
    ]) assert.equal(check(source).bound, false, source)
  } finally {
    fs.rmSync(root, { recursive: true, force: true })
  }
})
