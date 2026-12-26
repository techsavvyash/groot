import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"
import { contracts } from "../src/contracts-cli.ts"

const scaffold = path.resolve(import.meta.dirname, "../src/scaffold.ts")
test("exports generated contracts without executing project code and rejects stale registration", async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-contract-"))
  const run = (cwd: string, ...args: string[]) =>
    spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const root = path.join(dir, "demo")
    assert.equal(run(root, "generate", "service", "shipping/quote").status, 0)
    assert.equal(run(root, "generate", "http", "shipping/quote").status, 0)
    assert.equal(run(root, "generate", "mcp", "shipping/quote").status, 0)
    const config = path.join(root, "src/modules/shipping/config.ts")
    fs.writeFileSync(
      config,
      `import { Config } from "@groot/typescript-runtime"; throw new Error("project code executed"); export const Settings = Config.group("shipping", {});`,
    )
    const install = spawnSync("npm", ["install", "--ignore-scripts"], {
      cwd: root,
      encoding: "utf8",
    })
    assert.equal(install.status, 0, install.stderr)
    assert.equal(run(root, "wire").status, 0)
    const result = await contracts(root)
    assert.ok(result.openapi.paths["/v1/shipping/quote"])
    assert.deepEqual(
      result.tools.tools.map((tool) => tool.name),
      ["shipping_quote"],
    )
    fs.appendFileSync(path.join(root, "src/bootstrap/composition.generated.ts"), "// stale\n")
    await assert.rejects(contracts(root), /stale/)
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})
