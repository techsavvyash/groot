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
    assert.equal(run(project, "generate", "http", "payments/create").status, 0)
    assert.equal(run(project, "generate", "errors", "payments").status, 0)
    assert.equal(run(project, "generate", "error", "payments/invalid-payment", "--kind", "invalid").status, 0)
    const moduleDir = path.join(project, "src/modules/payments")
    const moduleFile = path.join(moduleDir, "module.ts")
    fs.writeFileSync(
      moduleFile,
      `import { Groot, Config } from "@groot/typescript-runtime"; import * as Context from "effect/Context"; import * as Effect from "effect/Effect"; import { PaymentsSettings as Settings } from "../../settings.js"; import { CreateService } from "./app/create.js"; import { Create } from "./ports/inbound/create.js";
import { Store } from "./ports/outbound/store.js";
const selector = Config.selector(Settings, "backend", "payments.backend") as Effect.Effect<"memory", Config.ConfigError, Settings>;
const MemoryService = Effect.succeed({ read: () => "memory" });
const Repository = Groot.family("repository").as(Store).providers(Groot.provide(MemoryService).named("memory")).select(selector);
export const Module = Groot.module({ name: "payments", services: Groot.services(Repository, Groot.provide(CreateService).as(Create)) }); // retained edit\n`,
    )

    fs.mkdirSync(path.join(moduleDir, "ports/outbound"), { recursive: true })
    fs.writeFileSync(path.join(moduleDir, "ports/outbound/store.ts"), `import * as Context from "effect/Context"; export class Store extends Context.Service<Store, { read(): string }>()("Store") {}`)
    fs.writeFileSync(
      path.join(moduleDir, "app/create.ts"),
      `import * as fs from "node:fs"; import * as Effect from "effect/Effect"; import { Store } from "../ports/outbound/store.js"; export const CreateService = Effect.gen(function* () { yield* Store; fs.writeFileSync("acquired", "yes"); return { execute: (value: string) => Effect.succeed(value) } })`,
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
    assert.equal(run(project, "wire").status, 0)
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

test("native transport declarations govern exposure and metadata edits fail closed", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-native-bootstrap-"))
  const run = (cwd: string, ...args: string[]) => spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    assert.equal(run(project, "generate", "service", "shipping/quote").status, 0)
    assert.equal(run(project, "generate", "http", "shipping/quote").status, 0)
    const native = path.join(project, "src/bootstrap/transports.ts")
    const source = fs.readFileSync(native, "utf8")
    assert.match(source, /shipping/)
    const registrations = path.join(project, "src/modules/shipping/adapters/inbound/http/registrations.ts")
    assert.match(fs.readFileSync(registrations, "utf8"), /shipping/)
    fs.writeFileSync(registrations, "export const Registrations = [] as const\n")
    assert.notEqual(run(project, "check-wire").status, 0)
    assert.equal(run(project, "wire").status, 0)
    assert.doesNotMatch(fs.readFileSync(path.join(project, "src/bootstrap/composition.generated.ts"), "utf8"), /http: true &&/)
    const metadata = path.join(project, ".groot.json")
    const data = JSON.parse(fs.readFileSync(metadata, "utf8")); data[0].http = true
    fs.writeFileSync(metadata, JSON.stringify(data))
    assert.notEqual(run(project, "wire").status, 0)
    assert.doesNotMatch(fs.readFileSync(path.join(project, "src/bootstrap/composition.generated.ts"), "utf8"), /http: true &&/)
  } finally { fs.rmSync(dir, { recursive: true, force: true }) }
})

test("bootstrap ignores dead declarations and refuses unverifiable reachability", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-bootstrap-dead-"))
  const run = (cwd: string, ...args: string[]) => spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    assert.equal(run(project, "generate", "service", "shipping/quote").status, 0)
    assert.equal(run(project, "generate", "http", "shipping/quote").status, 0)
    const transport = path.join(project, "src/bootstrap/transports.ts")
    const source = fs.readFileSync(transport, "utf8")
    const call = source.match(/Http\.transport\(\[.*?\]\)/)![0]
    fs.writeFileSync(transport, source.replace(/Groot\.transports\(.*\)/, "Groot.transports()") + `\nfunction unused() { return ${call} }\n`)
    const app = path.join(project, "src/bootstrap/application.ts")
    fs.appendFileSync(app, `\nconst unused = Groot.application({ name: "unused", modules: [], transports: Transports })\n`)
    assert.equal(run(project, "wire").status, 0)
    const composition = fs.readFileSync(path.join(project, "src/bootstrap/composition.generated.ts"), "utf8")
    assert.match(composition, /http: false &&/)
    assert.match(composition, /Cannot safely determine reachable providers/)
  } finally { fs.rmSync(dir, { recursive: true, force: true }) }
})
