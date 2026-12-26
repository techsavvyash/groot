import assert from "node:assert/strict"
import { spawn, spawnSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"

const scaffold = path.resolve(import.meta.dirname, "../src/scaffold.ts")
test("generates multiple services and protects existing edits", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-scaffold-"))
  const run = (cwd: string, ...args: string[]) =>
    spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    assert.equal(
      run(project, "generate", "service", "payments/create").status,
      0,
    )
    const service = path.join(project, "src/modules/payments/app/create.ts")
    fs.writeFileSync(service, "// user implementation\n")
    assert.equal(run(project, "generate", "http", "payments/create").status, 0)
    assert.equal(
      run(project, "generate", "service", "payments/refund").status,
      0,
    )
    assert.equal(fs.readFileSync(service, "utf8"), "// user implementation\n")
    const module = path.join(project, "src/modules/payments/module.ts")
    assert.match(fs.readFileSync(module, "utf8"), /RefundService/)
    fs.appendFileSync(module, "// user edit\n")
    assert.notEqual(
      run(project, "generate", "mcp", "payments/create").status,
      0,
    )
    assert.match(fs.readFileSync(module, "utf8"), /user edit/)
    assert.equal(
      fs.readFileSync(path.join(project, ".npmrc"), "utf8"),
      "install-links=true\n",
    )
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test("wire composes module settings and startup validates before acquisition", async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-scaffold-config-"))
  const run = (cwd: string, ...args: string[]) =>
    spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    assert.equal(
      run(project, "generate", "service", "payments/create").status,
      0,
    )
    assert.equal(run(project, "generate", "errors", "payments").status, 0)
    assert.equal(run(project, "generate", "error", "payments/invalid-payment", "--kind", "invalid").status, 0)
    const moduleDir = path.join(project, "src/modules/payments")
    const moduleFile = path.join(moduleDir, "module.ts")
    fs.writeFileSync(
      moduleFile,
      `import { Groot, Config } from "@groot/typescript-runtime"; import * as Context from "effect/Context"; import * as Effect from "effect/Effect"; import { PaymentsSettings as Settings } from "../../settings.js"; import { CreateService } from "./app/create.js"; import { Create } from "./ports/inbound/create.js";
class Store extends Context.Service<Store, { read(): string }>()("Store") {}
const selector = Config.selector(Settings, "backend", "payments.backend") as Effect.Effect<"memory", Config.ConfigError, Settings>;
const Repository = Groot.family("repository").as(Store).providers(Groot.provide(Effect.succeed({ read: () => "memory" })).named("memory")).select(selector);
export const Module = Groot.module({ name: "payments", services: Groot.services(Groot.provide(CreateService).as(Create), Repository) }); // retained edit\n`,
    )

    fs.writeFileSync(
      path.join(moduleDir, "app/create.ts"),
      `import * as fs from "node:fs"; import * as Effect from "effect/Effect"; export const CreateService = Effect.sync(() => { fs.writeFileSync("acquired", "yes"); return { execute: (value: string) => Effect.succeed(value) } })`,
    )

    fs.writeFileSync(
      path.join(moduleDir, "config.ts"),
      `import { Config } from "@groot/typescript-runtime"\nexport const Settings = Config.group("payments", { limit: Config.integer("limit", { min: 1, required: true }), backend: Config.provider("backend", { values: ["memory", "ghost"], default: "ghost" }) })\n`,
    )
    assert.equal(run(project, "generate", "module", "shipping-profiles").status, 0)
    assert.equal(run(project, "generate", "config", "shipping-profiles").status, 0)
    fs.writeFileSync(path.join(project, "src/modules/shipping-profiles/config.ts"), `import { Config } from "@groot/typescript-runtime"; export const Settings = Config.group("shipping_profiles", { limit: Config.integer("limit", { default: 5 }) });`)
    assert.equal(run(project, "wire").status, 0)
    assert.match(fs.readFileSync(moduleFile, "utf8"), /retained edit/)
    let result = spawnSync("npm", ["install", "--ignore-scripts"], {
      cwd: project,
      encoding: "utf8",
    })
    assert.equal(result.status, 0, result.stderr)
    result = spawnSync("npm", ["run", "build"], {
      cwd: project,
      encoding: "utf8",
    })
    assert.equal(result.status, 0, result.stdout + result.stderr)
    result = spawnSync(process.execPath, ["dist/index.js"], {
      cwd: project,
      encoding: "utf8",
      env: { ...process.env, GROOT_PAYMENTS__LIMIT: "0" },
      timeout: 5000,
    })
    assert.notEqual(result.status, 0)
    assert.match(result.stderr + result.stdout, /payments.limit/)
    assert.equal(fs.existsSync(path.join(project, "acquired")), false)
    result = spawnSync(process.execPath, ["dist/index.js"], {
      cwd: project,
      encoding: "utf8",
      env: { ...process.env, GROOT_PAYMENTS__LIMIT: "10" },
      timeout: 5000,
    })
    assert.notEqual(result.status, 0)
    assert.match(result.stderr + result.stdout, /Unknown provider/)
    assert.equal(fs.existsSync(path.join(project, "acquired")), false)
    const child = spawn(process.execPath, ["dist/index.js"], {
      cwd: project,
      env: {
        ...process.env,
        GROOT_PAYMENTS__LIMIT: "10",
        GROOT_PAYMENTS__BACKEND: "memory",
        GROOT_ADDR: "127.0.0.1:0",
      },
      stdio: "ignore",
    })
    try {
      for (
        let i = 0;
        i < 50 && !fs.existsSync(path.join(project, "acquired"));
        i++
      )
        await new Promise((resolve) => setTimeout(resolve, 100))
      assert.equal(fs.existsSync(path.join(project, "acquired")), true)
    } finally {
      child.kill("SIGTERM")
    }
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test("module, config, ports and layout refactor preserve handwritten files", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-module-gen-"))
  const run = (cwd: string, ...args: string[]) =>
    spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    assert.equal(
      run(project, "generate", "module", "payments", "--layout", "split")
        .status,
      0,
    )
    assert.equal(run(project, "generate", "config", "payments").status, 0)
    assert.equal(run(project, "generate", "errors", "payments").status, 0)
    assert.equal(run(project, "generate", "error", "payments/invalid-payment", "--kind", "invalid").status, 0)
    assert.match(fs.readFileSync(path.join(project, "src/modules/payments/errors.ts"), "utf8"), /payments.invalid_payment/)

    assert.equal(run(project, "generate", "service", "payments/create").status, 0)
    assert.equal(run(project, "refactor", "module", "payments", "--layout", "split").status, 0)
    assert.match(fs.readFileSync(path.join(project, "src/modules/payments/services.ts"), "utf8"), /CreateService/)

    assert.equal(
      run(project, "generate", "port", "outbound", "payments/store").status,
      0,
    )
    assert.equal(
      run(project, "refactor", "module", "payments", "--layout", "compact")
        .status,
      0,
    )
    const module = path.join(project, "src/modules/payments/module.ts")
    fs.appendFileSync(module, "// user edit\n")
    assert.notEqual(
      run(project, "refactor", "module", "payments", "--layout", "split")
        .status,
      0,
    )
    assert.match(fs.readFileSync(module, "utf8"), /user edit/)
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})
