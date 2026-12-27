import * as fs from "node:fs"
import * as path from "node:path"
import { spawnSync } from "node:child_process"
import { fileURLToPath, pathToFileURL } from "node:url"
import { createRequire } from "node:module"
import * as Effect from "effect/Effect"
import { model } from "./model-cli.ts"
import { StaticTransportReader, validTransportAddress, type SchemaNode, type StartupString } from "./transport-schema.ts"
import { readProtectedAccess } from "./access-contract.ts"
import { readFaultCatalog } from "./fault-catalog.ts"
import { resolveStartupAddresses } from "./startup-address.ts"

/** Export generated native contracts without importing application modules. */
export async function contracts(root: string, environment = "") {
  root = path.resolve(root)
  const scaffold = path.join(
    path.dirname(fileURLToPath(import.meta.url)),
    "scaffold.ts",
  )
  const checked = spawnSync(process.execPath, [scaffold, "check-wire"], {
    cwd: root,
    encoding: "utf8",
  })
  if (checked.status !== 0)
    throw new Error("unsupported or stale native registration; run groot wire")
  const metadata = JSON.parse(
    fs.readFileSync(path.join(root, ".groot.json"), "utf8"),
  ) as { feature: string; name: string; http: boolean; mcp: boolean }[]
  if (
    !Array.isArray(metadata) ||
    metadata.some(
      (x) =>
        !x ||
        typeof x.feature !== "string" ||
        typeof x.name !== "string" ||
        typeof x.http !== "boolean" ||
        typeof x.mcp !== "boolean",
    )
  )
    throw new Error("invalid native registration metadata")
  const registrations = new Map<string, typeof metadata[number]>()
  for (const item of metadata) {
    const key = `${item.feature}/${item.name}`
    const existing = registrations.get(key)
    if (existing) {
      if (existing.http && item.http || existing.mcp && item.mcp)
        throw new Error("duplicate native transport registration")
      existing.http ||= item.http
      existing.mcp ||= item.mcp
    } else registrations.set(key, { ...item })
  }
  const normalized = [...registrations.values()]

  const projected = model(root)
  const operationIds = new Set(projected.operations.map((op) => op.id))
  const routes = new Set(projected.routes.map((route) => route.id)),
    tools = new Set(projected.tools.map((tool) => tool.id))
  if (
    normalized.some(
      (x) =>
        !operationIds.has(`operation:${x.feature}/${x.name}`) ||
        routes.has(`route:${x.feature}/${x.name}`) !== x.http ||
        tools.has(`tool:${x.feature}/${x.name}`) !== x.mcp,
    ) ||
    operationIds.size !== normalized.length
  )
    throw new Error("unsupported dynamic native registration")
  const host = new Map(projected.hosts.map((item) => [item.id, item.enabled]))
  let runtimePath: string
  try {
    runtimePath = createRequire(path.join(root, "package.json")).resolve(
      "@groot/typescript-runtime",
    )
  } catch {
    throw new Error(
      "installed TypeScript runtime is required to export contracts",
    )
  }
  const runtime = (await import(
    pathToFileURL(runtimePath).href
  )) as {
    exportContracts?: (operations: readonly unknown[], protectedAccess?: boolean) => { openapi: { paths: Record<string, unknown> }; tools: { tools: { name: string; inputSchema?: unknown; outputSchema?: unknown }[] } }
    materializeSchema?: (node: SchemaNode, definitions: Record<string, SchemaNode>) => unknown
    Config?: typeof import("@groot/typescript-runtime").Config
    startupOptions?: typeof import("@groot/typescript-runtime").startupOptions
  }
  if (typeof runtime.exportContracts !== "function")
    throw new Error(
      "installed TypeScript runtime does not support contract export",
    )
  if (environment) {
    if (typeof runtime.startupOptions !== "function") throw new Error("installed TypeScript runtime does not support transport profiles")
    const profile = runtime.startupOptions(path.join(root, "groot.yaml"), process.env)
    for (const transport of ["http", "mcp"] as const) {
      const id = "host:" + transport
      if (profile[transport] && !host.has(id)) throw new Error(`deployment enables ${transport} but the application does not declare that host`)
      host.set(id, profile[transport])
    }
  }
  const reader = new StaticTransportReader(root)
  const catalogs = new Map(normalized.map(({ feature }) => [feature, readFaultCatalog(root, feature).map(entry => entry.definition)]))
  const active = normalized.flatMap(item => (["http", "mcp"] as const).flatMap(transport => {
    if (!item[transport] || host.get("host:" + transport) !== true) return []
    const native = reader.read(item.feature, item.name, transport)
    const address: StartupString = transport === "http"
      ? native?.metadata.path ?? "/v1/" + item.feature + "/" + item.name
      : native?.metadata.toolName ?? (item.feature + "_" + item.name).replaceAll("-", "_")
    return [{ item, transport, native, address }]
  }))
  const resolved = await resolveStartupAddresses(root, runtime.Config, environment, active.map(entry => entry.address))
  const registered = new Set<string>()
  const operations = active.map(({ item, transport, native }, index) => {
    const address = resolved[index]!
    if (!validTransportAddress(transport, address)) throw new Error("resolved native " + transport + " address is invalid")
    const normalizedAddress = transport === "http" ? address.replace(/\{[^}]+\}/g, "{}") : address
    const key = transport + ":" + (transport === "http" ? native?.metadata.method ?? "POST" : "") + ":" + normalizedAddress
    if (registered.has(key)) throw new Error("duplicate resolved native " + transport + " registration")
    registered.add(key)
    let contract: Record<string, unknown> | undefined
    if (native?.input && native.output) {
      if (typeof runtime.materializeSchema !== "function")
        throw new Error("installed TypeScript runtime does not support typed contracts; run groot runtime update and npm ci")
      const { declaredErrors: _, path: _path, toolName: _toolName, ...annotations } = native.metadata
      contract = {
        ...annotations,
        ...(transport === "http" ? {path:address} : {toolName:address}),
        input: runtime.materializeSchema(native.input, native.definitions),
        output: runtime.materializeSchema(native.output, native.definitions),
      }
    }
    return {
      feature: item.feature,
      name: item.name,
      http: transport === "http",
      mcp: transport === "mcp",
      execute: Effect.succeed,
      faults: catalogs.get(item.feature) ?? [],
      declaredErrors: native?.metadata.declaredErrors ?? [],
      ...(contract ? { contract } : {}),
    }
  })
  return runtime.exportContracts(operations, readProtectedAccess(root))
}
if (
  process.argv[1] &&
  fs.realpathSync(process.argv[1]) ===
    fs.realpathSync(fileURLToPath(import.meta.url))
) {
  try {
    if (!process.argv[2]) throw new Error("usage: contracts-cli.ts ROOT")
    process.stdout.write(
      JSON.stringify(await contracts(process.argv[2], process.argv[3])) + "\n",
    )
  } catch (error) {
    console.error(error instanceof Error ? error.message : error)
    process.exitCode = 1
  }
}
