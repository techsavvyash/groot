import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import { deepEqual } from "node:assert/strict"
import { test } from "node:test"
import { check } from "../src/check-cli.ts"

test("finds ambient and unmanaged execution by symbol identity", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-purity-"))
  try {
    const deps = fileURLToPath(new URL("../../../node_modules", import.meta.url))
    fs.symlinkSync(deps, path.join(root, "node_modules"), "junction")
    fs.writeFileSync(path.join(root, "tsconfig.json"), JSON.stringify({
      compilerOptions: { target: "ES2022", module: "NodeNext", strict: true, types: ["node"], skipLibCheck: true },
      include: ["src"],
    }))
    fs.writeFileSync(path.join(root, "package.json"), '{"type":"module"}')
    const app = path.join(root, "src/modules/shop/app")
    fs.mkdirSync(app, { recursive: true })
    fs.writeFileSync(path.join(root, "src/exports.ts"), 'export { runSync as force } from "effect/Effect"\n')
    fs.writeFileSync(path.join(app, "capabilities.ts"), `
import * as Effect from "effect/Effect"
import { force as reexported } from "../../../exports.js"
const executeEffect = Effect.runSync
export const forced = executeEffect(Effect.succeed(42))
export const viaReexport = reexported(Effect.succeed(42))
const { runSync: destructured } = Effect
export const viaDestructuring = destructured(Effect.succeed(42))
export const detached = Promise.resolve(42)
const executorName = "runSync"
export const bracket = Effect[executorName](Effect.succeed(42))
export const viaCall = Effect.runSync.call(undefined, Effect.succeed(42))
import { ManagedRuntime } from "effect"
import * as Layer from "effect/Layer"
const runtime = ManagedRuntime.make(Layer.empty)
export const launched = runtime.runSync(Effect.succeed(42))
export const clock = globalThis.Date.now()
export const fs = process.getBuiltinModule("node:fs")?.readFileSync("file")
import { createRequire as makeRequire } from "node:module"
export const unmanaged = makeRequire(import.meta.url)
const enqueue = globalThis.queueMicrotask
enqueue(() => {})
import * as Context from "effect/Context"
import { runSyncWith as withContext } from "effect/Effect"
export const contextLaunch = withContext(Context.empty())(Effect.succeed("unmanaged"))
export const withVariants = [
  Effect.runForkWith(Context.empty()), Effect.runCallbackWith(Context.empty()),
  Effect.runPromiseWith(Context.empty()), Effect.runPromiseExitWith(Context.empty()),
  Effect.runSyncExitWith(Context.empty()),
]
const AmbientDate = globalThis.Date
export const currentTime = new AmbientDate()
export const suppliedTime = new AmbientDate(0).toISOString()
const ambient = globalThis.process
export const environment = ambient.env.NODE_ENV
export const indexed = ambient["env"].NODE_ENV
const { env: processEnvironment } = process
export const observed = processEnvironment.NODE_ENV
const supplied = { env: { NODE_ENV: "fixture" } }
export const suppliedEnvironment = supplied.env.NODE_ENV
const local = { now: () => 42, resolve: () => 42, runSync: () => 42 }
export const looksSimilar = [local.now(), local.resolve(), local.runSync()]
`)
    const diagnostics = check(root).map(x => x.chain.at(-1))
    deepEqual(diagnostics, ["Effect.runSync", "Effect.runSync", "Effect.runSync", "Promise.resolve", "Effect.runSync", "Effect.runSync", "ManagedRuntime.runSync", "DateConstructor.now", "getBuiltinModule", "createRequire", "queueMicrotask",
      "Effect.runSyncWith", "Effect.runForkWith", "Effect.runCallbackWith", "Effect.runPromiseWith", "Effect.runPromiseExitWith", "Effect.runSyncExitWith",
      "Date", "process.env", "process.env", "process.env"])
  } finally { fs.rmSync(root, { recursive: true, force: true }) }
})
