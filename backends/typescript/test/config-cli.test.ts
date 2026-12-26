import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { test } from "node:test"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { inspectConfig } from "../src/config-cli.ts"

test("extracts static typed definitions matching the portable example", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-config-extract-"))
  try {
    const payments = path.join(root, "src/modules/payments"),
      postgres = path.join(root, "src/modules/postgres")
    fs.mkdirSync(payments, { recursive: true })
    fs.mkdirSync(postgres, { recursive: true })
    fs.writeFileSync(
      path.join(payments, "config.ts"),
      `import { Config as C } from "@groot/typescript-runtime"; const options = { default: 100000, min: 1, lifecycle: "reloadable" }; export const Settings = C.group("payments", { max: C.int64("max_amount", options), allow: C.boolean("allow_refunds", { default: false, lifecycle: "reloadable" }), storage: C.provider("storage.provider", { values: ["memory", "postgres"], default: "memory" }) });`,
    )
    fs.writeFileSync(
      path.join(postgres, "config.ts"),
      `import { Config } from "@groot/typescript-runtime"; export const Settings = Config.group("postgres", { dsn: Config.secret("dsn", { required: true, when: { key: "payments.storage.provider", equals: "postgres" } }), max: Config.integer("max_connections", { default: 5, min: 1 }) });`,
    )
    const expected = JSON.parse(
      fs.readFileSync(
        path.resolve(
          import.meta.dirname,
          "../../../tests/config/definitions.json",
        ),
        "utf8",
      ),
    )
    assert.deepEqual(inspectConfig(root), expected)
    fs.writeFileSync(
      path.join(payments, "config.ts"),
      `import { Config } from "@groot/typescript-runtime"; let options = {default: 1}; export const Settings = Config.group("payments", { x: Config.integer("x", options) });`,
    )
    assert.throws(() => inspectConfig(root), /immutable/)
    fs.writeFileSync(
      path.join(payments, "config.ts"),
      `import { Config } from "@groot/typescript-runtime"; const options = {sensitive: false}; options.sensitive = true; export const Settings = Config.group("payments", { x: Config.string("x", options) });`,
    )
    assert.throws(() => inspectConfig(root), /may be mutated/)
    fs.writeFileSync(
      path.join(payments, "config.ts"),
      `import { Config } from "@groot/typescript-runtime"; export const Settings = Config.group("payments", {}); export const bad = ;`,
    )
    assert.throws(() => inspectConfig(root), /invalid TypeScript/)
  } finally {
    fs.rmSync(root, { recursive: true, force: true })
  }
})

test("CLI runs through a symlinked source path", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-config-link-"))
  try {
    const link = path.join(root, "config-cli.ts")
    fs.symlinkSync(
      path.resolve(import.meta.dirname, "../src/config-cli.ts"),
      link,
    )
    const result = spawnSync(process.execPath, [link, root], {
      encoding: "utf8",
    })
    assert.equal(result.status, 0)
    assert.deepEqual(JSON.parse(result.stdout), [])
  } finally {
    fs.rmSync(root, { recursive: true, force: true })
  }
})
