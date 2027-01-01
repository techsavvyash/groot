import assert from "node:assert/strict"
import { spawn, spawnSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import { createServer } from "node:net"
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
    assert.equal(run(project, "generate", "mcp", "payments/create").status, 0)
    assert.equal(run(project, "generate", "service", "payments/estimate").status, 0)
    assert.match(fs.readFileSync(module, "utf8"), /EstimateService/)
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
    const created = run(dir, "new", "demo")
    assert.equal(created.status, 0, created.stderr)
    const project = path.join(dir, "demo")
    assert.equal(
      run(project, "generate", "service", "payments/create").status,
      0,
    )
    assert.equal(run(project, "generate", "http", "payments/create").status, 0)
    assert.equal(run(project, "generate", "mcp", "payments/create").status, 0)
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
    let result = spawnSync("npm", ["install", "--ignore-scripts"], {
      cwd: project,
      encoding: "utf8",
    })
    assert.equal(result.status, 0, result.stderr)
    const wired = run(project, "wire")
    assert.equal(wired.status, 0, wired.stderr)
    assert.match(fs.readFileSync(moduleFile, "utf8"), /retained edit/)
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
    const stdio = spawn(process.execPath, ["dist/index.js"], { cwd: project, env: { ...process.env, GROOT_MCP_TRANSPORT: "stdio", GROOT_PAYMENTS__LIMIT: "10", GROOT_PAYMENTS__BACKEND: "memory" }, stdio: ["pipe", "pipe", "pipe"] })
    let protocol = "", errors = ""; stdio.stdout.on("data", chunk => { protocol += chunk }); stdio.stderr.on("data", chunk => { errors += chunk })
    const messages = [ {jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}}, {jsonrpc:"2.0",method:"notifications/initialized"}, {jsonrpc:"2.0",id:2,method:"tools/list",params:{}}, {jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"payments_create",arguments:{value:"x"}}} ]
    stdio.stdin.end(messages.map(message => JSON.stringify(message)).join("\n") + "\n")
    const [status] = await new Promise<[number | null, NodeJS.Signals | null]>(resolve => stdio.once("exit", (code, signal) => resolve([code, signal])))
    assert.equal(status, 0, errors)
    const responses = protocol.trim().split("\n").map(line => JSON.parse(line))
    assert.ok(responses.some(response => response.id === 3 && response.result?.structuredContent?.result === "x"), protocol + errors + fs.readFileSync(path.join(project, "src/bootstrap/composition.generated.ts"), "utf8"))
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test("extends a native error catalog and preserves local edits and file ownership", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-catalog-"))
  const run = (cwd: string, ...args: string[]) =>
    spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    const generate = (name: string) => run(project, "generate", "error", "books/" + name,
      "--kind", "conflict", "--detail", "limit:integer")
    assert.equal(run(project, "generate", "module", "books").status, 0)
    assert.equal(generate("duplicate").status, 0)
    const relative = "src/modules/books/errors.ts"
    const catalog = path.join(project, relative)
    const ledger = path.join(project, ".groot/state.json")
    const custom = fs.readFileSync(catalog, "utf8")
      .replace('message: "Duplicate"', 'message: "Invoice already issued"')
      .replace('}\n])', '}, // handwritten note\n] as const)')
    fs.writeFileSync(catalog, custom)
    assert.ok(custom.includes("// handwritten note"))
    const result = generate("discount-limit")
    assert.equal(result.status, 0, result.stderr)
    assert.equal(generate("already-paid").status, 0)
    const source = fs.readFileSync(catalog, "utf8")
    assert.ok(source.startsWith(custom.slice(0, custom.indexOf("] as const"))))
    assert.match(source, /books\.discount_limit.*"limit":"integer"/)
    assert.match(source, /books\.already_paid/)
    assert.equal(JSON.parse(fs.readFileSync(ledger, "utf8")).generatedFiles[relative], undefined)

    // The native catalog can be ahead of the generator's own manifest.
    for (const edit of [source.replace("books.duplicate", "books.overlap"),
      source.replace('"Duplicate"', '"Overlap"'), source.replace("catalog([", "catalog([...dynamic,")]) {
      fs.writeFileSync(catalog, edit)
      assert.notEqual(generate("overlap").status, 0)
      assert.equal(fs.readFileSync(catalog, "utf8"), edit)
      assert.equal(fs.existsSync(path.join(project, "src/modules/books/errors/overlap.ts")), false)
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
    const created = run(dir, "new", "demo")
    assert.equal(created.status, 0, created.stderr)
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
    assert.equal(run(project, "generate", "error", "payments/limit-reached", "--kind", "conflict", "--detail", "limit:integer", "--detail", "reason:string").status, 0)
    const catalog = fs.readFileSync(path.join(project, "src/modules/payments/errors.ts"), "utf8")
    assert.match(catalog, /category: "conflict".*message: "Limit reached".*status: 409.*"limit":"integer"/)
    const failure = fs.readFileSync(path.join(project, "src/modules/payments/errors/limit-reached.ts"), "utf8")
    assert.match(failure, /"limit": Schema.Int/)
    assert.match(failure, /"reason": Schema.String/)
    assert.match(failure, /details: Schema.Struct/)
    assert.equal(run(project, "generate", "error", "payments/reserved", "--kind", "conflict", "--detail", "message:string", "--detail", "cause:string").status, 0)
    assert.notEqual(run(project, "generate", "error", "payments/bad", "--kind", "conflict", "--detail", "secret:object").status, 0)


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
    const metadata = path.join(project, ".groot/state.json")
    const data = JSON.parse(fs.readFileSync(metadata, "utf8")); data.operations[0].http = true
    fs.writeFileSync(metadata, JSON.stringify(data))
    assert.notEqual(run(project, "wire").status, 0)
    assert.doesNotMatch(fs.readFileSync(path.join(project, "src/bootstrap/composition.generated.ts"), "utf8"), /http: true &&/)
  } finally { fs.rmSync(dir, { recursive: true, force: true }) }
})

test("wire forwards only declared HTTP host options without evaluating them", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-host-options-"))
  const run = (cwd: string, ...args: string[]) => spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    const app = path.join(project, "src/bootstrap/application.ts")
    const output = path.join(project, "src/bootstrap/composition.generated.ts")
    const initial = fs.readFileSync(app, "utf8")
    const existing = fs.readFileSync(output, "utf8")
    assert.doesNotMatch(existing, /Application\.(httpMiddleware|cors)\b/)
    const source = (props: string) => initial.replace("Groot.application({", "Groot.application({ " + props + ",")
    fs.writeFileSync(app, 'import { cors } from "./web.js"\n' + source("cors, httpMiddleware: []"))
    fs.writeFileSync(path.join(project, "src/bootstrap/web.ts"),
      'throw new Error("bootstrap executed")\nexport const cors = { allowedOrigins: ["https://app.example.test"] }\n')
    assert.notEqual(run(project, "check-wire").status, 0)
    assert.equal(run(project, "wire").status, 0)
    assert.match(fs.readFileSync(output, "utf8"), /httpMiddleware: Application\.httpMiddleware, cors: Application\.cors,/)
    fs.writeFileSync(app, source("cors: undefined, cors: undefined"))
    assert.notEqual(run(project, "wire").status, 0)
    fs.writeFileSync(app, initial)
    assert.equal(run(project, "wire").status, 0)
    assert.equal(fs.readFileSync(output, "utf8"), existing)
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
    assert.match(composition, /return \{ operations: \[\]/)
    assert.doesNotMatch(composition, /Layer.build/)
  } finally { fs.rmSync(dir, { recursive: true, force: true }) }
})

test("wire resolves the actual imported port and keeps the last valid graph on failure", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-port-identity-"))
  const run = (cwd: string, ...args: string[]) => {
    const result = spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
    return result
  }
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    fs.symlinkSync(path.resolve(import.meta.dirname, "../../../node_modules"), path.join(project, "node_modules"), "dir")
    for (const [kind, target] of [
      ["service", "pricing/quote"], ["service", "insurance/quote"],
      ["service", "shipping/estimate"], ["http", "shipping/estimate"], ["mcp", "shipping/estimate"],
    ]) {
      const result = run(project, "generate", kind!, target!)
      assert.equal(result.status, 0, result.stderr)
    }
    const pricing = path.join(project, "src/modules/pricing/module.ts")
    const shipping = path.join(project, "src/modules/shipping/module.ts")
    const shippingSource = fs.readFileSync(shipping, "utf8")
    fs.writeFileSync(pricing, fs.readFileSync(pricing, "utf8").replace('name: "pricing",', 'name: "pricing", exports: [Quote],'))
    fs.writeFileSync(shipping, shippingSource.replace('name: "shipping",', 'name: "shipping", imports: ["pricing"],'))
    fs.writeFileSync(path.join(project, "src/modules/shipping/app/estimate.ts"), `
import * as Effect from "effect/Effect"
import { Quote as Pricing } from "../../pricing/ports/inbound/quote.js"
export const EstimateService = Effect.map(Pricing, provider => ({ execute: provider.execute }))
`)
    for (const action of ["wire", "check-wire"]) {
      const result = run(project, action)
      assert.equal(result.status, 0, result.stderr)
    }
    const output = path.join(project, "src/bootstrap/composition.generated.ts")
    const before = fs.readFileSync(output, "utf8")
    assert.match(before, /PricingInbound_Quote } from "\.\.\/modules\/pricing\/ports\/inbound\/quote.js"/)
    assert.match(before, /provider: ShippingInbound_Estimate, requires: \[PricingInbound_Quote\]/)
    assert.doesNotMatch(before, /requires: \[InsuranceInbound_Quote\]/)
    fs.writeFileSync(shipping, shippingSource)
    for (const action of ["wire", "check-wire"]) {
      const result = run(project, action)
      assert.notEqual(result.status, 0)
      assert.match(result.stderr, /must be exported by its module and imported/)
      assert.equal(fs.readFileSync(output, "utf8"), before)
    }
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test("generated HTTP and MCP operations pin captured configuration during reload", { timeout: 120000 }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-pin-"))
  const run = (cwd: string, ...args: string[]) => spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    for (const args of [["service", "shipping/quote"], ["http", "shipping/quote"], ["mcp", "shipping/quote"], ["config", "shipping"]]) {
      const result = run(project, "generate", ...args)
      assert.equal(result.status, 0, result.stderr)
    }
    fs.writeFileSync(path.join(project, "src/modules/shipping/config.ts"), `import { Config } from "@groot/typescript-runtime"; export const Settings = Config.group("shipping", { maxAmount: Config.integer("max_amount", { default: 10, lifecycle: "reloadable" }) })`)
    fs.writeFileSync(path.join(project, "src/modules/shipping/app/quote.ts"), `import * as Effect from "effect/Effect"; import { ShippingSettings } from "../../../settings.js"; export const QuoteService = Effect.gen(function* () { const cfg = yield* ShippingSettings; return { execute: (value: string) => Effect.gen(function* () { const first = (yield* cfg.snapshot).maxAmount; if (value === "hold") yield* Effect.sleep(2500); const second = (yield* cfg.snapshot).maxAmount; return String(first) + "/" + String(second) }) } })`)
    let result = spawnSync("npm", ["install", "--ignore-scripts"], { cwd: project, encoding: "utf8" }); assert.equal(result.status, 0, result.stderr)
    result = run(project, "wire"); assert.equal(result.status, 0, result.stderr)
    result = spawnSync("npm", ["run", "build"], { cwd: project, encoding: "utf8" }); assert.equal(result.status, 0, result.stdout + result.stderr)
    const config = path.join(project, "config/default.yaml"); fs.mkdirSync(path.dirname(config), { recursive: true }); fs.writeFileSync(config, "shipping:\n  max_amount: 10\n")
    const socket = createServer(); await new Promise<void>(resolve => socket.listen(0, "127.0.0.1", resolve))
    const port = (socket.address() as { port: number }).port; await new Promise<void>(resolve => socket.close(() => resolve()))
    const base = `http://127.0.0.1:${port}`
    const http = spawn(process.execPath, ["dist/index.js"], { cwd: project, env: { ...process.env, GROOT_MCP_STDIO: "false", GROOT_ADDR: `127.0.0.1:${port}` }, stdio: "ignore" })
    try {
      let ready = false
      for (let i = 0; i < 100 && !ready; i++) { try { ready = (await fetch(base + "/healthz")).ok } catch {} if (!ready) await new Promise(resolve => setTimeout(resolve, 100)) }
      assert.ok(ready)
      const call = async (value: string) => (await (await fetch(base + "/v1/shipping/quote", {method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({value})})).json() as {result:string}).result
      const held = call("hold")
      await new Promise(resolve => setTimeout(resolve, 400))
      fs.writeFileSync(config, "shipping:\n  max_amount: 20\n")
      await new Promise(resolve => setTimeout(resolve, 1400))
      assert.equal(await call("new"), "20/20")
      assert.equal(await held, "10/10")
    } finally { http.kill("SIGTERM"); await new Promise(resolve => http.once("exit", resolve)) }
    fs.writeFileSync(config, "shipping:\n  max_amount: 10\n")
    const child = spawn(process.execPath, ["dist/index.js"], { cwd: project, env: { ...process.env, GROOT_MCP_STDIO: "true" }, stdio: ["pipe", "pipe", "pipe"] })
    let output = "", errors = ""; child.stdout.on("data", chunk => { output += chunk }); child.stderr.on("data", chunk => { errors += chunk })
    const send = (message: object) => child.stdin.write(JSON.stringify(message) + "\n")
    send({jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}})
    for (let i = 0; i < 100 && !output.includes('"id":1'); i++) await new Promise(resolve => setTimeout(resolve, 100))
    assert.match(output, /"id":1/, errors)
    send({jsonrpc:"2.0",method:"notifications/initialized"})
    send({jsonrpc:"2.0",id:2,method:"tools/call",params:{name:"shipping_quote",arguments:{value:"hold"}}})
    await new Promise(resolve => setTimeout(resolve, 700))
    fs.writeFileSync(config, "shipping:\n  max_amount: 20\n")
    await new Promise(resolve => setTimeout(resolve, 1400))
    send({jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"shipping_quote",arguments:{value:"new"}}})
    await new Promise(resolve => setTimeout(resolve, 1800)); child.stdin.end()
    const status = await new Promise<number | null>(resolve => child.once("exit", resolve)); assert.equal(status, 0, errors)
    const replies = output.trim().split("\n").map(line => JSON.parse(line))
    assert.equal(replies.find(reply => reply.id === 2)?.result?.structuredContent?.result, "10/10", output + errors)
    assert.equal(replies.find(reply => reply.id === 3)?.result?.structuredContent?.result, "20/20", output + errors)
  } finally { fs.rmSync(dir, { recursive: true, force: true }) }
})

test("symbolic startup names resolve in generated hosts and exported contracts", { timeout: 120000 }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-names-"))
  const run = (cwd: string, ...args: string[]) => spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    for (const args of [["service", "shipping/quote"], ["http", "shipping/quote"], ["http", "shipping/estimate", "--uses", "Quote"], ["mcp", "shipping/estimate", "--uses", "Quote"], ["config", "shipping"]]) {
      const result = run(project, "generate", ...args); assert.equal(result.status, 0, result.stderr)
    }
    fs.writeFileSync(path.join(project, "src/modules/shipping/config.ts"), `import { Config } from "@groot/typescript-runtime"; export const Settings = Config.group("shipping", { prefix: Config.string("prefix", { default: "/custom", lifecycle: "startup" }), tool: Config.string("tool", { default: "custom_estimate", lifecycle: "startup" }) })`)
    for (const transport of ["http", "mcp"]) {
      const metadata = transport === "http" ? `{path:{concat:[{config:"shipping.prefix"},"/quote"]}}` : `{toolName:{config:"shipping.tool"}}`
      fs.writeFileSync(path.join(project, `src/modules/shipping/adapters/inbound/${transport}/estimate.ts`), `import { Effect, Schema } from "effect"; export const Input = Schema.Struct({value:Schema.String}); export const Output = Schema.Struct({result:Schema.String}); export const Metadata = ${metadata} as const; export const declaredErrors = [] as const; export const handle = (service: {execute(value:string): Effect.Effect<string, unknown>}, input: typeof Input.Type) => Effect.map(service.execute(input.value), result => ({result}))`)
    }
    let result = spawnSync("npm", ["install", "--ignore-scripts"], { cwd: project, encoding: "utf8" }); assert.equal(result.status, 0, result.stderr)
    result = run(project, "wire"); assert.equal(result.status, 0, result.stderr)
    result = spawnSync("npm", ["run", "build"], { cwd: project, encoding: "utf8" }); assert.equal(result.status, 0, result.stdout + result.stderr)
    const exported = spawnSync(process.execPath, [path.resolve(import.meta.dirname, "../src/contracts-cli.ts"), project], {encoding:"utf8"}); assert.equal(exported.status, 0, exported.stderr)
    const contract = JSON.parse(exported.stdout); assert.ok(contract.openapi.paths["/custom/quote"]); assert.ok(contract.tools.tools.some((tool: {name:string}) => tool.name === "custom_estimate"))
    const collision = spawnSync(process.execPath, ["dist/index.js"], {cwd:project, encoding:"utf8", timeout:5000, env:{...process.env,GROOT_SHIPPING__PREFIX:"/v1/shipping"}})
    assert.notEqual(collision.status, 0); assert.match(collision.stderr + collision.stdout, /duplicate transport registration/)
    const socket = createServer(); await new Promise<void>(resolve => socket.listen(0, "127.0.0.1", resolve)); const port = (socket.address() as {port:number}).port; await new Promise<void>(resolve => socket.close(() => resolve()))
    const base = `http://127.0.0.1:${port}`; const child = spawn(process.execPath, ["dist/index.js"], {cwd:project, env:{...process.env,GROOT_ADDR:`127.0.0.1:${port}`,GROOT_SHIPPING__PREFIX:"/override"},stdio:"ignore"})
    try { let ready = false; for (let i=0;i<100 && !ready;i++) { try { ready=(await fetch(base+"/healthz")).ok } catch {} if (!ready) await new Promise(resolve=>setTimeout(resolve,100)) } assert.ok(ready); const live = await (await fetch(base+"/openapi.json")).json() as {paths:Record<string,unknown>}; assert.ok(live.paths["/override/quote"]) } finally { child.kill("SIGTERM"); await new Promise(resolve => child.once("exit", resolve)) }
    const stdio = spawn(process.execPath, ["dist/index.js"], {cwd:project,env:{...process.env,GROOT_MCP_STDIO:"true",GROOT_SHIPPING__TOOL:"override_estimate"},stdio:["pipe","pipe","pipe"]})
    let output = "", errors = ""; stdio.stdout.on("data", chunk => output += chunk); stdio.stderr.on("data", chunk => errors += chunk)
    stdio.stdin.end([{jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-11-25",clientInfo:{name:"test",version:"1"},capabilities:{}}},{jsonrpc:"2.0",method:"notifications/initialized"},{jsonrpc:"2.0",id:2,method:"tools/list",params:{}}].map(message => JSON.stringify(message)).join("\n") + "\n")
    assert.equal(await new Promise(resolve => stdio.once("exit", resolve)), 0, errors)
    const reply = output.trim().split("\n").map(line => JSON.parse(line)).find(message => message.id === 2)
    assert.ok(reply.result.tools.some((tool: {name:string}) => tool.name === "override_estimate"), output + errors)
  } finally { fs.rmSync(dir, {recursive:true,force:true}) }
})

test(
  "generated application accepts an optional telemetry layer and flushes HTTP and MCP observations",
  { timeout: 120000 },
  async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-otel-"))
    const run = (cwd: string, ...args: string[]) =>
      spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
    try {
      assert.equal(run(dir, "new", "demo").status, 0)
      const project = path.join(dir, "demo")
      for (const args of [
        ["service", "shipping/quote"],
        ["http", "shipping/quote"],
        ["mcp", "shipping/quote"],
      ]) {
        const result = run(project, "generate", ...args)
        assert.equal(result.status, 0, result.stderr)
      }
      const installed = spawnSync("npm", ["install", "--ignore-scripts"], {
        cwd: project,
        encoding: "utf8",
      })
      assert.equal(installed.status, 0, installed.stderr)
      fs.rmSync(path.join(project, "node_modules/effect"), { recursive: true, force: true })
      fs.symlinkSync(
        path.resolve(import.meta.dirname, "../../../node_modules/effect"),
        path.join(project, "node_modules/effect"),
        "dir",
      )
      for (const name of [
        "@effect/opentelemetry",
        "@opentelemetry/sdk-trace",
        "@opentelemetry/sdk-metrics",
      ]) {
        const target = path.join(project, "node_modules", name)
        fs.mkdirSync(path.dirname(target), { recursive: true })
        if (!fs.existsSync(target))
          fs.symlinkSync(path.resolve(import.meta.dirname, "../../../node_modules", name), target, "dir")
      }
      fs.writeFileSync(
        path.join(project, "src/bootstrap/telemetry.ts"),
        `import * as fs from "node:fs"; import * as NodeSdk from "@effect/opentelemetry/NodeSdk"; import { InMemorySpanExporter, SimpleSpanProcessor } from "@opentelemetry/sdk-trace"; import { InMemoryMetricExporter, PeriodicExportingMetricReader, AggregationTemporality } from "@opentelemetry/sdk-metrics";
const spans = new InMemorySpanExporter(); const metrics = new InMemoryMetricExporter(AggregationTemporality.CUMULATIVE);
class Processor extends SimpleSpanProcessor { override async shutdown() { fs.writeFileSync("otel-spans.json", JSON.stringify(spans.getFinishedSpans().map(s => s.attributes))); await super.shutdown() } }
class Reader extends PeriodicExportingMetricReader { override async onShutdown() { await this.forceFlush(); fs.writeFileSync("otel-metrics.json", JSON.stringify(metrics.getMetrics())); await super.onShutdown() } }
export const telemetry = NodeSdk.layer(() => ({ resource:{serviceName:"generated-test"}, spanProcessor:new Processor({exporter:spans}), metricReader:new Reader({exporter:metrics,exportIntervalMillis:60000}) }))`,
      )
      const app = path.join(project, "src/bootstrap/application.ts")
      fs.writeFileSync(
        app,
        `import { telemetry } from "./telemetry.js"\n` +
          fs
            .readFileSync(app, "utf8")
            .replace("transports: Transports", "transports: Transports, telemetry"),
      )
      let result = run(project, "wire")
      if (result.status !== 0) {
        const diagnostics = spawnSync("npm", ["run", "typecheck"], { cwd: project, encoding: "utf8" })
        assert.fail(result.stderr + diagnostics.stdout + diagnostics.stderr)
      }
      result = spawnSync("npm", ["run", "build"], { cwd: project, encoding: "utf8" })
      assert.equal(result.status, 0, result.stdout + result.stderr)
      const socket = createServer()
      await new Promise<void>((resolve) => socket.listen(0, "127.0.0.1", resolve))
      const port = (socket.address() as { port: number }).port
      await new Promise<void>((resolve) => socket.close(() => resolve()))
      const base = `http://127.0.0.1:${port}`
      const child = spawn(process.execPath, ["dist/index.js"], {
        cwd: project,
        env: { ...process.env, GROOT_ADDR: `127.0.0.1:${port}` },
        stdio: ["ignore", "pipe", "pipe"],
      })
      let logs = ""
      child.stderr.on("data", (chunk) => (logs += chunk))
      try {
        let ready = false
        for (let i = 0; i < 100 && !ready; i++) {
          try {
            ready = (await fetch(base + "/healthz")).ok
          } catch {}
          if (!ready) await new Promise((resolve) => setTimeout(resolve, 100))
        }
        assert.ok(ready, logs)
        assert.equal(
          (
            await fetch(base + "/v1/shipping/quote", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({ value: "x" }),
            })
          ).status,
          200,
        )
        const headers: Record<string, string> = {
          "content-type": "application/json",
          accept: "application/json, text/event-stream",
        }
        const rpc = (body: object) =>
          fetch(base + "/mcp", { method: "POST", headers, body: JSON.stringify(body) })
        const init = await rpc({
          jsonrpc: "2.0",
          id: 1,
          method: "initialize",
          params: {
            protocolVersion: "2025-11-25",
            clientInfo: { name: "test", version: "1" },
            capabilities: {},
          },
        })
        headers["mcp-session-id"] = init.headers.get("mcp-session-id")!
        headers["mcp-protocol-version"] = "2025-11-25"
        await rpc({ jsonrpc: "2.0", method: "notifications/initialized" })
        const called = await (
          await rpc({
            jsonrpc: "2.0",
            id: 2,
            method: "tools/call",
            params: { name: "shipping_quote", arguments: { value: "x" } },
          })
        ).text()
        assert.match(called, /"result":"x"/)
        const invalid = await (
          await rpc({
            jsonrpc: "2.0",
            id: 3,
            method: "tools/call",
            params: { name: "shipping_quote", arguments: { value: 123 } },
          })
        ).text()
        assert.match(invalid, /error|isError/)
      } finally {
        child.kill("SIGTERM")
        await new Promise((resolve) => child.once("exit", resolve))
      }
      const spans = JSON.parse(fs.readFileSync(path.join(project, "otel-spans.json"), "utf8"))
      assert.ok(spans.some((span: Record<string, string>) => span.transport === "http"))
      assert.equal(spans.filter((span: Record<string, string>) => span.transport === "mcp").length, 2)
      const exportedMetrics = fs.readFileSync(path.join(project, "otel-metrics.json"), "utf8")
      assert.match(exportedMetrics, /groot.operation.duration/)
      assert.match(exportedMetrics, /groot.invalid_request/)
    } finally {
      fs.rmSync(dir, { recursive: true, force: true })
    }
  },
)

test("generates service dependencies and literal transport addresses", { timeout: 120000 }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-declare-"))
  const run = (cwd: string, ...args: string[]) =>
    spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    for (const args of [
      ["module", "payments"],
      ["port", "outbound", "payments/payment-store"],
      ["adapter", "outbound", "payments/memory", "--implements", "PaymentStore", "--bind"],
      ["service", "payments/create", "--requires", "PaymentStore"],
      ["http", "payments/create", "--method", "GET", "--path", "/v1/payments"],
      ["mcp", "payments/create", "--name", "create_payment"],
    ]) {
      const result = run(project, "generate", ...args)
      assert.equal(result.status, 0, args.join(" ") + " " + result.stderr)
    }
    assert.notEqual(
      run(project, "generate", "service", "payments/invalid", "--requires", "MissingPort").status,
      0,
    )
    assert.notEqual(
      run(project, "generate", "http", "payments/create", "--uses", "Create", "--path", "/../unsafe")
        .status,
      0,
    )
    assert.equal(fs.existsSync(path.join(project, "src/modules/payments/app/invalid.ts")), false)
    const service = fs.readFileSync(path.join(project, "src/modules/payments/app/create.ts"), "utf8")
    assert.match(service, /yield\* PaymentStore/)
    let result = spawnSync("npm", ["install", "--ignore-scripts"], { cwd: project, encoding: "utf8" })
    assert.equal(result.status, 0, result.stderr)
    result = run(project, "wire")
    assert.equal(result.status, 0, result.stderr)
    result = spawnSync("npm", ["test"], { cwd: project, encoding: "utf8" })
    assert.equal(result.status, 0, result.stdout + result.stderr)
    const socket = createServer()
    await new Promise<void>((resolve) => socket.listen(0, "127.0.0.1", resolve))
    const port = (socket.address() as { port: number }).port
    await new Promise<void>((resolve) => socket.close(() => resolve()))
    const base = `http://127.0.0.1:${port}`,
      child = spawn(process.execPath, ["dist/index.js"], {
        cwd: project,
        env: { ...process.env, GROOT_ADDR: `127.0.0.1:${port}` },
        stdio: "ignore",
      })
    try {
      let ready = false
      for (let i = 0; i < 100 && !ready; i++) {
        try {
          ready = (await fetch(base + "/healthz")).ok
        } catch {}
        if (!ready) await new Promise((resolve) => setTimeout(resolve, 100))
      }
      assert.ok(ready)
      const response = await fetch(base + "/v1/payments?value=hello")
      assert.equal(response.status, 200)
      assert.deepEqual(await response.json(), { result: "hello" })
    } finally {
      child.kill("SIGTERM")
      await new Promise((resolve) => child.once("exit", resolve))
    }
    const stdio = spawn(process.execPath, ["dist/index.js"], {
      cwd: project,
      env: { ...process.env, GROOT_MCP_STDIO: "true" },
      stdio: ["pipe", "pipe", "pipe"],
    })
    let output = "",
      errors = ""
    stdio.stdout.on("data", (chunk) => (output += chunk))
    stdio.stderr.on("data", (chunk) => (errors += chunk))
    stdio.stdin.end(
      [
        {
          jsonrpc: "2.0",
          id: 1,
          method: "initialize",
          params: {
            protocolVersion: "2025-11-25",
            clientInfo: { name: "test", version: "1" },
            capabilities: {},
          },
        },
        { jsonrpc: "2.0", method: "notifications/initialized" },
        {
          jsonrpc: "2.0",
          id: 2,
          method: "tools/call",
          params: { name: "create_payment", arguments: { value: "hello" } },
        },
      ]
        .map((x) => JSON.stringify(x))
        .join("\n") + "\n",
    )
    assert.equal(await new Promise((resolve) => stdio.once("exit", resolve)), 0, errors)
    const reply = output
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line))
      .find((x) => x.id === 2)
    assert.deepEqual(reply.result.structuredContent, { result: "hello" })
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test("generator accepts multiple outbound requirements and controller transport options", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-generator-options-"))
  const run = (cwd: string, ...args: string[]) =>
    spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const project = path.join(dir, "demo")
    for (const args of [
      ["module", "payments"],
      ["port", "outbound", "payments/payment-store"],
      ["port", "outbound", "payments/audit-store"],
      ["service", "payments/create", "--requires", "PaymentStore,AuditStore"],
      [
        "http",
        "payments/preview",
        "--uses",
        "Create",
        "--controller",
        "Estimates",
        "--method",
        "POST",
        "--path",
        "/v1/preview",
      ],
      [
        "mcp",
        "payments/preview",
        "--uses",
        "Create",
        "--controller",
        "Estimates",
        "--name",
        "preview_payment",
      ],
    ]) {
      const result = run(project, "generate", ...args)
      assert.equal(result.status, 0, args.join(" ") + " " + result.stderr)
    }
    for (const transport of ["http", "mcp"]) {
      const source = fs.readFileSync(
        path.join(project, "src/modules/payments/adapters/inbound", transport, "preview.ts"),
        "utf8",
      )
      assert.match(source, /result: Schema.String/)
      assert.doesNotMatch(source, /results: Schema.Array/)
    }
    const service = fs.readFileSync(path.join(project, "src/modules/payments/app/create.ts"), "utf8")
    assert.match(service, /yield\* PaymentStore/)
    assert.match(service, /yield\* AuditStore/)
    assert.match(
      fs.readFileSync(
        path.join(project, "src/modules/payments/adapters/inbound/http/preview.ts"),
        "utf8",
      ),
      /"path":"\/v1\/preview"/,
    )
    assert.match(
      fs.readFileSync(path.join(project, "src/modules/payments/adapters/inbound/mcp/preview.ts"), "utf8"),
      /"toolName":"preview_payment"/,
    )
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test(
  "profile preflight rejects undeclared hosts and skips disabled address metadata",
  { timeout: 120000 },
  async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-profile-"))
    const run = (cwd: string, ...args: string[]) =>
      spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
    try {
      assert.equal(run(dir, "new", "demo").status, 0)
      const project = path.join(dir, "demo")
      for (const args of [
        ["service", "shipping/quote"],
        ["http", "shipping/estimate", "--uses", "Quote"],
        ["mcp", "shipping/quote"],
        ["config", "shipping"],
      ]) {
        const r = run(project, "generate", ...args)
        assert.equal(r.status, 0, r.stderr)
      }
      fs.writeFileSync(
        path.join(project, "src/modules/shipping/config.ts"),
        `import { Config } from "@groot/typescript-runtime"; export const Settings = Config.group("shipping", { prefix: Config.string("prefix", { lifecycle: "startup" }) })`,
      )
      fs.writeFileSync(
        path.join(project, "src/modules/shipping/app/quote.ts"),
        `import * as fs from "node:fs"; import * as Effect from "effect/Effect"; export const QuoteService = Effect.sync(() => { fs.writeFileSync("acquired", "yes"); return {execute: (value: string) => Effect.succeed(value)} })`,
      )
      fs.writeFileSync(
        path.join(project, "src/modules/shipping/adapters/inbound/http/estimate.ts"),
        `import { Effect, Schema } from "effect"; export const Input=Schema.Struct({value:Schema.String}); export const Output=Schema.Struct({result:Schema.String}); export const Metadata={path:{concat:[{config:"shipping.prefix"},"/estimate"]}} as const; export const declaredErrors=[] as const; export const handle=(service:{execute(value:string):Effect.Effect<string,unknown>}, input:typeof Input.Type)=>Effect.map(service.execute(input.value),result=>({result}))`,
      )
      let result = spawnSync("npm", ["install", "--ignore-scripts"], { cwd: project, encoding: "utf8" })
      assert.equal(result.status, 0, result.stderr)
      result = run(project, "wire")
      assert.equal(result.status, 0, result.stderr)
      result = spawnSync("npm", ["run", "build"], { cwd: project, encoding: "utf8" })
      assert.equal(result.status, 0, result.stdout + result.stderr)
      const contractCLI = path.resolve(import.meta.dirname, "../src/contracts-cli.ts"),
        env = { ...process.env, GROOT_HTTP_ENABLED: "false", GROOT_MCP_ENABLED: "true" }
      result = spawnSync(process.execPath, [contractCLI, project], { env, encoding: "utf8" })
      assert.notEqual(result.status, 0)
      assert.match(result.stderr, /registration key has no default/)
      result = spawnSync(process.execPath, [contractCLI, project, "test"], { env, encoding: "utf8" })
      assert.equal(result.status, 0, result.stderr)
      const document = JSON.parse(result.stdout)
      assert.deepEqual(Object.keys(document.openapi.paths), [])
      assert.ok(document.tools.tools.some((tool: { name: string }) => tool.name === "shipping_quote"))
      result = spawnSync(process.execPath, [contractCLI, project, "test"], {
        env: { ...env, GROOT_HTTP_ENABLED: "true" },
        encoding: "utf8",
      })
      assert.notEqual(result.status, 0)
      result = spawnSync(process.execPath, [contractCLI, project, "test"], {
        env: { ...env, GROOT_HTTP_ENABLED: "true", GROOT_MCP_STDIO: "true" },
        encoding: "utf8",
      })
      assert.equal(result.status, 0, result.stderr)
      result = spawnSync(process.execPath, [contractCLI, project, "test"], {
        env: {
          ...env,
          GROOT_HTTP_ENABLED: "true",
          GROOT_MCP_STDIO: "false",
          GROOT_MCP_TRANSPORT: "stdio",
        },
        encoding: "utf8",
      })
      assert.notEqual(result.status, 0)
      const stdio = spawn(process.execPath, ["dist/index.js"], {
        cwd: project,
        env: { ...env, GROOT_MCP_STDIO: "true" },
        stdio: ["pipe", "pipe", "pipe"],
      })
      let output = "",
        errors = ""
      stdio.stdout.on("data", (chunk) => (output += chunk))
      stdio.stderr.on("data", (chunk) => (errors += chunk))
      stdio.stdin.end(
        [
          {
            jsonrpc: "2.0",
            id: 1,
            method: "initialize",
            params: {
              protocolVersion: "2025-11-25",
              clientInfo: { name: "test", version: "1" },
              capabilities: {},
            },
          },
          { jsonrpc: "2.0", method: "notifications/initialized" },
          { jsonrpc: "2.0", id: 2, method: "tools/list", params: {} },
        ]
          .map((x) => JSON.stringify(x))
          .join("\n") + "\n",
      )
      assert.equal(await new Promise((resolve) => stdio.once("exit", resolve)), 0, errors)
      assert.ok(output.includes("shipping_quote"))
      assert.ok(fs.existsSync(path.join(project, "acquired")))
      fs.rmSync(path.join(project, "acquired"))
      const transports = path.join(project, "src/bootstrap/transports.ts")
      const originalTransports = fs.readFileSync(transports, "utf8")
      let source = originalTransports.replace(/Http\.transport\(\[[^\]]*\]\),?\s*/g, "")
      fs.writeFileSync(transports, source)
      result = run(project, "wire")
      assert.equal(result.status, 0, result.stderr)
      result = spawnSync("npm", ["run", "build"], { cwd: project, encoding: "utf8" })
      assert.equal(result.status, 0, result.stdout + result.stderr)
      result = spawnSync(process.execPath, ["dist/index.js"], {
        cwd: project,
        env: { ...env, GROOT_HTTP_ENABLED: "true", GROOT_MCP_STDIO: "false" },
        encoding: "utf8",
        timeout: 5000,
      })
      assert.notEqual(result.status, 0)
      assert.match(result.stdout + result.stderr, /deployment enables http/)
      assert.equal(fs.existsSync(path.join(project, "acquired")), false)
      result = spawnSync(process.execPath, [contractCLI, project, "test"], {
        env: { ...env, GROOT_HTTP_ENABLED: "true" },
        encoding: "utf8",
      })
      assert.notEqual(result.status, 0)
      assert.match(result.stderr, /deployment enables http/)
      fs.writeFileSync(transports, originalTransports.replace(/Mcp\.transport\(\[[^\]]*\]\),?\s*/g, ""))
      result = run(project, "wire")
      assert.equal(result.status, 0, result.stderr)
      result = spawnSync("npm", ["run", "build"], { cwd: project, encoding: "utf8" })
      assert.equal(result.status, 0, result.stdout + result.stderr)
      result = spawnSync(process.execPath, ["dist/index.js"], {
        cwd: project,
        env: { ...env, GROOT_HTTP_ENABLED: "false", GROOT_MCP_ENABLED: "true", GROOT_MCP_STDIO: "false" },
        encoding: "utf8",
        timeout: 5000,
      })
      assert.notEqual(result.status, 0)
      assert.match(result.stdout + result.stderr, /deployment enables mcp/)
      assert.equal(fs.existsSync(path.join(project, "acquired")), false)
      result = spawnSync(process.execPath, [contractCLI, project, "test"], {
        env: { ...env, GROOT_HTTP_ENABLED: "false", GROOT_MCP_ENABLED: "true" },
        encoding: "utf8",
      })
      assert.notEqual(result.status, 0)
      assert.match(result.stderr, /deployment enables mcp/)
    } finally {
      fs.rmSync(dir, { recursive: true, force: true })
    }
  },
)

test("custom typed ports receive working typed transport handlers", { timeout: 120000 }, () => {
  const dir=fs.mkdtempSync(path.join(os.tmpdir(),"groot-typed-port-"))
  const run=(cwd:string,...args:string[])=>spawnSync(process.execPath,[scaffold,...args],{cwd,encoding:"utf8"})
  try {
    assert.equal(run(dir,"new","demo").status,0); const root=path.join(dir,"demo")
    assert.equal(run(root,"generate","service","shipping/quote").status,0)
    fs.writeFileSync(path.join(root,"src/modules/shipping/ports/inbound/quote.ts"),`import * as Context from "effect/Context"; import type * as Effect from "effect/Effect"; export class Quote extends Context.Service<Quote, { calculate(value:number): Effect.Effect<number> }>()("shipping/Quote") {}`)
    fs.writeFileSync(path.join(root,"src/modules/shipping/app/quote.ts"),`import * as Effect from "effect/Effect"; export const QuoteService=Effect.succeed({calculate:(value:number)=>Effect.succeed(value)})`)
    let result=spawnSync("npm",["install","--ignore-scripts"],{cwd:root,encoding:"utf8"}); assert.equal(result.status,0,result.stderr)
    for (const transport of ["http","mcp"]) { result=run(root,"generate",transport,"shipping/estimate","--uses","Quote"); assert.equal(result.status,0,result.stderr) }
    result=run(root,"wire"); if(result.status!==0){ const check=spawnSync("npm",["run","typecheck"],{cwd:root,encoding:"utf8"}); assert.fail(result.stderr+check.stdout+check.stderr) }
    result=spawnSync("npm",["run","typecheck"],{cwd:root,encoding:"utf8"}); assert.equal(result.status,0,result.stdout+result.stderr)
    for (const transport of ["http","mcp"]) assert.match(fs.readFileSync(path.join(root,`src/modules/shipping/adapters/inbound/${transport}/estimate.ts`),"utf8"),/service0\.calculate\(input\.value\)/)
    result=spawnSync("npm",["run","build"],{cwd:root,encoding:"utf8"}); assert.equal(result.status,0,result.stdout+result.stderr)
    result=spawnSync(process.execPath,["--test","test/shipping-estimate-http.test.mjs","test/shipping-estimate-mcp.test.mjs"],{cwd:root,encoding:"utf8"}); assert.equal(result.status,0,result.stdout+result.stderr)
    fs.writeFileSync(path.join(root,"src/modules/shipping/ports/inbound/quote.ts"),`import * as Context from "effect/Context"; import type * as Effect from "effect/Effect"; export class Quote extends Context.Service<Quote, { calculate(value:number): Effect.Effect<number>; another(): Effect.Effect<number> }>()("shipping/Quote") {}`)
    result=run(root,"generate","http","shipping/unsupported","--uses","Quote"); assert.notEqual(result.status,0); assert.match(result.stderr,/exactly one method/)
    assert.equal(fs.existsSync(path.join(root,"src/modules/shipping/adapters/inbound/http/unsupported.ts")),false)
  } finally {fs.rmSync(dir,{recursive:true,force:true})}
})

test("wire recovers missing generated artifacts and removes obsolete typed handlers safely", () => {
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), "groot-wire-repair-"))
  const example = path.resolve(import.meta.dirname, "../../../examples/books-ts")
  const make = (name: string) => {
    const root = path.join(temp, name)
    fs.cpSync(example, root, { recursive: true, filter: source => !["node_modules", "dist", "tmp", "runtime"].includes(path.basename(source)) })
    // A clean workspace installs the toolkit only. Examples are source fixtures.
    fs.symlinkSync(path.resolve(import.meta.dirname, "../../../node_modules"), path.join(root, "node_modules"), "dir")
    return root
  }
  const run = (root: string) => spawnSync(process.execPath, [scaffold, "wire"], { cwd: root, encoding: "utf8" })
  try {
    for (const [name, removed, ledger] of [
      ["composition", "src/bootstrap/composition.generated.ts", true],
      ["settings-with-state", "src/settings.ts", true],
      ["composition-no-ledger", "src/bootstrap/composition.generated.ts", false],
      ["settings", "src/settings.ts", false],
      ["metadata", ".groot.json", true],
      ["metadata-no-ledger", ".groot.json", false],
    ] as const) {
      const root = make(name)
      // Pre-v2 projects can lose their operations list or their ledger
      // separately. Keep testing repairs without implicitly migrating them.
      if (!ledger || removed === ".groot.json") {
        const file = path.join(root, ".groot/state.json")
        const state = JSON.parse(fs.readFileSync(file, "utf8"))
        for (const [key, name] of Object.entries({ operations: ".groot.json", families: ".groot-families.json", bindings: ".groot-port-bindings.json", errors: ".groot-errors.json" })) {
          fs.writeFileSync(path.join(root, name), JSON.stringify(state[key], null, 2) + "\n")
          state.generatedFiles[name] = state.sectionHashes[key]
        }
        fs.writeFileSync(path.join(root, ".groot-generated.json"), JSON.stringify(state.generatedFiles))
        fs.rmSync(file)
      }
      fs.rmSync(path.join(root, removed))
      if (!ledger) fs.rmSync(path.join(root, ".groot-generated.json"))
      const result = run(root)
      assert.equal(result.status, 0, `${name}: ${result.stderr}`)
      assert.ok(fs.existsSync(path.join(root, removed)))
    }
    const lost = make("missing-complex-state")
    fs.rmSync(path.join(lost, ".groot/state.json"))
    const lostResult = run(lost)
    assert.notEqual(lostResult.status, 0)
    assert.match(lostResult.stderr, /restore .groot\/state.json/i)
    assert.equal(fs.existsSync(path.join(lost, ".groot/state.json")), false)

    const edited = make("edited")
    const composition = path.join(edited, "src/bootstrap/composition.generated.ts")
    fs.appendFileSync(composition, "// user edit\n")
    const before = fs.readFileSync(composition, "utf8")
    assert.notEqual(run(edited).status, 0)
    assert.equal(fs.readFileSync(composition, "utf8"), before)
    fs.rmSync(path.join(edited, ".groot/state.json"))
    assert.notEqual(run(edited).status, 0)
    assert.equal(fs.readFileSync(composition, "utf8"), before)

    const disabled = make("disabled-route")
    const disabledRegistration = path.join(disabled, "src/modules/invoices/adapters/inbound/http/registrations.ts")
    const registrationsBefore = fs.readFileSync(disabledRegistration, "utf8")
    const disabledController = path.join(disabled, "src/modules/invoices/adapters/inbound/http/invoices.controller.ts")
    const controllerBefore = fs.readFileSync(disabledController, "utf8")
    fs.writeFileSync(disabledRegistration, 'export const Registrations = [{"feature":"invoices","name":"list-plans","uses":["PlanLister"]}] as const\n')
    let disabledResult = run(disabled)
    assert.equal(disabledResult.status, 0, disabledResult.stderr)
    assert.equal(fs.readFileSync(disabledController, "utf8"), controllerBefore)
    const disabledItem = JSON.parse(fs.readFileSync(path.join(disabled, ".groot/state.json"), "utf8")).operations.find((item: {name:string; transport?:string}) => item.name === "preview" && item.transport === "http")
    assert.equal(disabledItem?.http, false)
    fs.writeFileSync(disabledRegistration, registrationsBefore)
    disabledResult = run(disabled)
    assert.equal(disabledResult.status, 0, disabledResult.stderr)
    assert.equal(fs.readFileSync(disabledController, "utf8"), controllerBefore)

    const linked = make("dangling-link")
    const missingTarget = path.join(linked, "missing-destination")
    fs.symlinkSync(missingTarget, path.join(linked, "src/modules/broken"), "dir")
    const linkedResult = spawnSync(process.execPath, [scaffold, "generate", "module", "broken"], { cwd: linked, encoding: "utf8" })
    assert.notEqual(linkedResult.status, 0)
    assert.match(linkedResult.stderr, /symbolic link/)
    assert.equal(fs.existsSync(missingTarget), false)

    const missingController = make("missing-controller")
    const controllerPath = "src/modules/invoices/adapters/inbound/http/invoices.controller.ts"
    fs.rmSync(path.join(missingController, controllerPath))
    const recoveredController = run(missingController)
    assert.equal(recoveredController.status, 0, recoveredController.stderr)
    assert.match(fs.readFileSync(path.join(missingController, controllerPath), "utf8"), /preview/)

    const guarded = make("edited-controller")
    const guardedController = path.join(guarded, controllerPath)
    fs.appendFileSync(guardedController, "// hand edit\n")
    const guardedBefore = fs.readFileSync(guardedController, "utf8")
    fs.writeFileSync(path.join(guarded, "src/modules/invoices/adapters/inbound/http/registrations.ts"), 'export const Registrations = [{"feature":"invoices","name":"list-plans","uses":["PlanLister"]}] as const\n')
    fs.rmSync(path.join(guarded, "src/modules/invoices/adapters/inbound/http/preview.ts"))
    assert.notEqual(run(guarded).status, 0)
    assert.equal(fs.readFileSync(guardedController, "utf8"), guardedBefore)

    const removed = make("removed-route")
    const registration = path.join(removed, "src/modules/invoices/adapters/inbound/http/registrations.ts")
    fs.writeFileSync(registration, 'export const Registrations = [{"feature":"invoices","name":"preview","uses":["Preview"],"controller":"Invoices"}] as const\n')
    fs.rmSync(path.join(removed, "src/modules/invoices/adapters/inbound/http/list-plans.ts"))
    const result = run(removed)
    assert.equal(result.status, 0, result.stderr)
    assert.doesNotMatch(fs.readFileSync(path.join(removed, "src/bootstrap/composition.generated.ts"), "utf8"), /inbound\/http\/list-plans\.js/)

    const controllerRemoved = make("removed-controller-route")
    fs.writeFileSync(path.join(controllerRemoved, "src/modules/invoices/adapters/inbound/http/registrations.ts"), 'export const Registrations = [{"feature":"invoices","name":"list-plans","uses":["PlanLister"]}] as const\n')
    fs.rmSync(path.join(controllerRemoved, "src/modules/invoices/adapters/inbound/http/preview.ts"))
    const repaired = run(controllerRemoved)
    assert.equal(repaired.status, 0, repaired.stderr)
    assert.equal(fs.readFileSync(path.join(controllerRemoved, controllerPath), "utf8"), "export {}\n")
  } finally { fs.rmSync(temp, { recursive: true, force: true }) }
})

test("wire recovers metadata for an implicit service transport", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "groot-implicit-repair-"))
  const run = (cwd: string, ...args: string[]) => spawnSync(process.execPath, [scaffold, ...args], { cwd, encoding: "utf8" })
  try {
    assert.equal(run(dir, "new", "demo").status, 0)
    const root = path.join(dir, "demo")
    assert.equal(run(root, "generate", "service", "shipping/quote").status, 0)
    assert.equal(run(root, "generate", "http", "shipping/quote").status, 0)
    fs.symlinkSync(path.resolve(import.meta.dirname, "../../../node_modules"), path.join(root, "node_modules"), "dir")
    let result = run(root, "wire")
    assert.equal(result.status, 0, result.stderr)
    const metadata = path.join(root, ".groot/state.json")
    const before = fs.readFileSync(metadata, "utf8")
    fs.rmSync(metadata)
    result = run(root, "wire")
    assert.equal(result.status, 0, result.stderr)
    const repaired = JSON.parse(fs.readFileSync(metadata, "utf8"))
    assert.deepEqual(repaired.operations, JSON.parse(before).operations)
    assert.deepEqual(repaired.sectionHashes, JSON.parse(before).sectionHashes)
    assert.equal(run(root, "check-wire").status, 0)
  } finally { fs.rmSync(dir, { recursive: true, force: true }) }
})
