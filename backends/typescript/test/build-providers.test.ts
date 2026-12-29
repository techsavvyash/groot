import assert from "node:assert/strict"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"
import { specializeProviders } from "../src/build-providers.ts"
import { inspectConfig } from "../src/config-cli.ts"

for (const pinBoth of [false, true]) {
  test(`fixed build keeps a shared adapter only while another family needs it (pin both: ${pinBoth})`, t => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-fixed-"))
    t.after(() => fs.rmSync(root, { recursive: true, force: true }))
    const dir = path.join(root, "src/modules/payments")
    fs.mkdirSync(dir, { recursive: true })
    const file = "src/modules/payments/services.ts"
    fs.writeFileSync(path.join(root, file), `
import { Groot as G, Config as C } from "@groot/typescript-runtime"
import { Settings } from "../../settings.js"
import { Store, Cache } from "./ports/outbound/index.js"
import { Memory, Shared as Remote } from "./adapters/outbound/shared.js"
import "./startup.js"
const Primary = Remote as typeof Remote, keep = 42
const backup = C.selector(Settings, "cache", "payments.cache")
export const services = G.services(
  G.family("repository").as(Store).providers(
    G.provide(Primary).named("remote"), G.provide(Memory).named("memory")
  ).select(C.selector(Settings, "repository", "payments.repository")),
  G.family("cache").as(Cache).providers(
    G.provide(Memory).named("memory"), G.provide(Remote).named("remote")
  ).select(backup)
)`)
    fs.writeFileSync(path.join(dir, "config.ts"), `
import { Config } from "@groot/typescript-runtime"
export const Settings = Config.group("payments", {
  repository: Config.provider("repository", { values: ["remote", "memory"], default: "remote", description: "Storage" }),
  cache: Config.provider("cache", { values: ["memory", "remote"], default: "remote" })
})`)
    const families = pinBoth ? ["repository", "cache"] : ["repository"]
    specializeProviders(root, families.map(name => ({
      family: "family:payments/" + name, file, selector: "payments." + name, choice: "memory",
    })))
    const services = fs.readFileSync(path.join(root, file), "utf8")
    assert.doesNotMatch(services, /Primary/)
    assert.match(services, /keep = 42/)
    assert.match(services, /import "\.\/startup\.js"/)
    assert.equal(services.includes("Shared as Remote"), !pinBoth)
    assert.equal(services.includes('named("remote")'), !pinBoth)
    const [cache, repository] = inspectConfig(root)
    assert.deepEqual(repository?.values, ["memory"])
    assert.equal(repository?.default, "memory")
    assert.equal(repository?.description, "Storage")
    assert.deepEqual(cache?.values, pinBoth ? ["memory"] : ["memory", "remote"])
    assert.equal(cache?.default, pinBoth ? "memory" : "remote")
  })
}
