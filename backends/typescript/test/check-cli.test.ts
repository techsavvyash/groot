import assert from "node:assert/strict"
import { test } from "node:test"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { check } from "../src/check-cli.ts"

test("rejects indirect domain dependencies, unmanaged execution and private cross-module imports", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-check-"))
  try {
    fs.writeFileSync(
      path.join(root, "tsconfig.json"),
      JSON.stringify({
        compilerOptions: { target: "ES2023", module: "NodeNext" },
        include: ["src"],
      }),
    )
    const put = (file: string, text: string) => {
      const target = path.join(root, "src/modules", file)
      fs.mkdirSync(path.dirname(target), { recursive: true })
      fs.writeFileSync(target, text)
    }
    put(
      "payments/domain/value.ts",
      `import { helper } from "../helper.js"; export const value = helper`,
    )
    put(
      "payments/helper.ts",
      `import * as http from "node:http"; export const helper = http`,
    )
    put(
      "payments/app/service.ts",
      `import * as Effect from "effect/Effect"; import { Other } from "../../shipping/ports/inbound/other.js"; Effect.runSync(Effect.succeed(1)); export { Other }`,
    )
    put("shipping/ports/inbound/other.ts", `export class Other {}`)
    put("payments/domain/actor.ts", 'import type { Heimdall } from "@techsavvyash/heimdall-sdk"')
    put("payments/app/authorization.ts", 'export { Heimdall } from "@techsavvyash/heimdall-sdk/effect"')
    put("payments/ports/outbound/identity.ts", 'export const fake = () => import("@techsavvyash/heimdall-sdk/testing")')
    put("payments/adapters/inbound/http.ts", 'import type { Heimdall } from "@techsavvyash/heimdall-sdk"')
    const diagnostics = check(root)
    assert.deepEqual(diagnostics.filter(d => d.rule === "GRT101" && d.chain.at(-1)?.startsWith("@techsavvyash/heimdall-sdk"))
      .map(d => d.file).sort(), [
      "src/modules/payments/app/authorization.ts",
      "src/modules/payments/domain/actor.ts",
      "src/modules/payments/ports/outbound/identity.ts",
    ])
    assert.ok(
      diagnostics.some(
        (d) => d.rule === "GRT101" && d.chain.at(-1) === "node:http",
      ),
    )
    assert.ok(diagnostics.some((d) => d.rule === "GRT102"))
    assert.ok(diagnostics.some((d) => d.rule === "GRT103"))
    assert.ok(
      diagnostics.every(
        (d) =>
          d.file && d.line > 0 && d.column > 0 && d.message && d.remediation,
      ),
    )
  } finally {
    fs.rmSync(root, { recursive: true, force: true })
  }
})
