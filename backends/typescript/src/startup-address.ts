import * as fs from "node:fs"
import * as path from "node:path"
import * as Effect from "effect/Effect"
import { parseDocument } from "yaml"
import { inspectConfig } from "./config-cli.ts"
import type { StartupString } from "./transport-schema.ts"

type NativeConfig = typeof import("@groot/typescript-runtime").Config
type Definition = import("@groot/typescript-runtime").Config.Definition

export function publicStartupKeys(root: string, expressions: readonly StartupString[]): Definition[] {
  const requested = new Set<string>()
  function visit(expression: StartupString): void {
    if (typeof expression === "string") return
    if ("config" in expression) requested.add(expression.config)
    else expression.concat.forEach(visit)
  }
  expressions.forEach(visit)
  if (!requested.size) return []
  const definitions = new Map(inspectConfig(root).map(definition => [definition.key, definition]))
  return [...requested].sort().map(key => {
    const definition = definitions.get(key)
    if (!definition || definition.type !== "string" || definition.lifecycle !== "startup" || definition.sensitive)
      throw new Error("registration requires a declared non-sensitive startup string key")
    return definition as Definition
  })
}

export async function resolveStartupAddresses(
  root: string, config: NativeConfig | undefined, environment: string, expressions: readonly StartupString[],
): Promise<string[]> {
  if (environment && (!/^[a-z][a-z0-9_-]*$/.test(environment) || environment === "default" || environment === "local"))
    throw new Error("invalid contract configuration environment")
  const definitions = publicStartupKeys(root, expressions)
  const values = new Map<string, string>()
  if (environment && definitions.length) {
    if (!config) throw new Error("installed runtime does not support public startup configuration")
    // Do not load unrelated keys to evaluate conditional requiredness.
    const publicDefinitions = definitions.map(definition => {
      if (!definition.when) return definition
      const { when: _, ...rest } = definition
      return { ...rest, required: true }
    })
    const fields = Object.fromEntries(publicDefinitions.map((definition, i) => ["field" + i, { definition }]))
    const env: Record<string, string | undefined> = {}
    for (const definition of publicDefinitions) {
      for (const name of [definition.key, ...(definition.aliases ?? [])]) {
        const variable = name.startsWith("GROOT_") ? name : "GROOT_" + name.replaceAll("-", "_").replaceAll(".", "__").toUpperCase()
        env[variable] = process.env[variable]
      }
    }
    try {
      const store = await Effect.runPromise(config.make({ prefix: "", fields, definitions: publicDefinitions }, {
        directory: addressConfigDirectory(root), environment, env, strict: false,
      }))
      for (const definition of definitions) {
        const value = await Effect.runPromise(store.service.explain(definition.key))
        if (!value?.present || typeof value.value !== "string") throw new Error("unavailable")
        values.set(definition.key, value.value)
      }
    } catch {
      throw new Error("cannot load public registration keys for the selected environment")
    }
  } else for (const definition of definitions) {
    if (typeof definition.default !== "string")
      throw new Error("registration key has no default; select a deployment with --env")
    values.set(definition.key, definition.default)
  }
  function resolve(expression: StartupString): string {
    if (typeof expression === "string") return expression
    if ("config" in expression) return values.get(expression.config)!
    return expression.concat.map(resolve).join("")
  }
  return expressions.map(resolve)
}

function addressConfigDirectory(root: string): string {
  const manifest = path.join(root, "groot.yaml")
  let directory = "config"
  if (fs.existsSync(manifest)) {
    const parsed = parseDocument(fs.readFileSync(manifest, "utf8"), { logLevel: "silent" })
    if (parsed.errors.length || parsed.warnings.length) throw new Error("invalid project manifest")
    const selected: unknown = parsed.getIn(["config", "directory"])
    if (selected !== undefined) {
      if (typeof selected !== "string" || selected === "" || path.isAbsolute(selected) || selected.split(/[\\/]/).some(item => item === "..")) {
        throw new Error("invalid project configuration directory")
      }
      directory = selected
    }
  }
  return path.join(root, directory)
}
