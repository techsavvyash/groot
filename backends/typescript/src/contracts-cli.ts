import { openState } from "./project-state.ts"
import * as fs from "node:fs"
import * as path from "node:path"
import { spawnSync } from "node:child_process"
import { fileURLToPath, pathToFileURL } from "node:url"
import { createRequire } from "node:module"
import * as Effect from "effect/Effect"
import { parseDocument } from "yaml"
import { model } from "./model-cli.ts"
import { StaticTransportReader, validTransportAddress, type SchemaNode, type StartupString } from "./transport-schema.ts"
import { readHeimdallAccess, readHeimdallContractOptions, readProtectedAccess } from "./access-contract.ts"
import { readFaultCatalog } from "./fault-catalog.ts"
import { nativeOperationDependencies } from "./access-dependencies.ts"
import { resolveStartupAddresses } from "./startup-address.ts"

/** Retain only source locations and diagnostic codes from the wire subprocess. */
export function wiringDiagnostic(stderr: string): string | undefined {
  for (const raw of stderr.slice(0, 65536).split(/\r?\n/)) {
    const line = raw.replaceAll("\\", "/")
    const diagnostic = /^([^:]{1,512}):(\d{1,7}):(\d{1,7}): TypeScript (TS[0-9]{1,8})(?:;|$)/.exec(line)
    const stale = /^stale wiring: ([^;]{1,512}); run groot wire$/.exec(line)
    const candidate = diagnostic?.[1] ?? stale?.[1]
    if (!candidate || candidate.startsWith("/") || candidate.split("/").some(part => !part || part === "." || part === ".." || !/^[A-Za-z0-9_. -]+$/.test(part))) continue
    if (diagnostic) return `${candidate}:${diagnostic[2]}:${diagnostic[3]}: TypeScript ${diagnostic[4]}`
    return `stale wiring: ${candidate}`
  }
  return undefined
}

/** Detect finite numeric nodes, including named definitions, without executing source. */
export function requiresFiniteSchemas(node: unknown): boolean {
  if (!node || typeof node !== "object") return false
  if (Array.isArray(node)) return node.some(requiresFiniteSchemas)
  const record = node as Record<string, unknown>
  return record.kind === "number" && record.finite === true || Object.values(record).some(requiresFiniteSchemas)
}

/** Verify native wiring before deriving any contract evidence. */
export function verifyWiring(root: string): void {
  const scaffold = path.join(
    path.dirname(fileURLToPath(import.meta.url)),
    "scaffold.ts",
  )
  const checked = spawnSync(process.execPath, [scaffold, "check-wire"], {
    cwd: root,
    encoding: "utf8",
  })
  if (checked.status !== 0) {
    const detail = wiringDiagnostic(checked.stderr ?? "")
    throw new Error("unsupported or stale native registration; run groot wire" + (detail ? ` (${detail})` : ""))
  }
}

/** Export generated native contracts without importing application modules. */
export async function contracts(root: string, environment = "") {
  root = path.resolve(root)
  verifyWiring(root)
  return renderContracts(root, environment)
}

export async function renderContracts(root: string, environment = "", shared?: { projected: ReturnType<typeof model>; reader: StaticTransportReader }) {
  const state = openState(root)
  if (!state.hasOperations) throw new Error("missing .groot/state.json. Restore the committed generator state")
  const metadata = state.read<{ feature: string; name: string; http: boolean; mcp: boolean }>("operations")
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
  const normalized = [...registrations.values()].filter(item => item.http || item.mcp)

  const reader = shared?.reader ?? new StaticTransportReader(root)
  const projected = shared?.projected ?? model(root, undefined, reader)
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
    exportContracts?: (operations: readonly unknown[], protectedAccess?: boolean, name?: string, accessOptions?: { publicOperations?: readonly string[]; sessionCookieName?: string; mcpResource?: string }) => { openapi: { paths: Record<string, unknown> }; tools: { tools: { name: string; inputSchema?: unknown; outputSchema?: unknown }[] } }
    materializeSchema?: (node: SchemaNode, definitions: Record<string, SchemaNode>) => unknown
    supportsFiniteSchemas?: boolean
    supportsAccessContracts?: boolean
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
  const protectedAccess = readProtectedAccess(root)
  const heimdall = readHeimdallAccess(root)
  const operationDependencies = heimdall ? nativeOperationDependencies(root) : new Map()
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
      if ((requiresFiniteSchemas(native.input) || requiresFiniteSchemas(native.output) || requiresFiniteSchemas(native.definitions)) && runtime.supportsFiniteSchemas !== true) throw new Error("installed TypeScript runtime does not support finite typed contracts; run groot runtime update and npm ci")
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
      ...(heimdall ? { dependencies: [...(operationDependencies.get(`operation:${item.feature}/${item.name}`)?.get(transport) ?? (() => { throw new Error("missing generated access dependencies") })())] } : {}),
      faults: catalogs.get(item.feature) ?? [],
      declaredErrors: native?.metadata.declaredErrors ?? [],
      ...(contract ? { contract } : {}),
    }
  })
  const manifestPath = path.join(root, "groot.yaml")
  let name = "Groot"
  if (fs.existsSync(manifestPath)) {
    const manifest = parseDocument(fs.readFileSync(manifestPath, "utf8"), { logLevel: "silent" })
    const value = manifest.get("name")
    if (manifest.errors.length || manifest.warnings.length || typeof value !== "string" || !/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(value)) throw new Error("invalid project name")
    name = value
  }
  const accessOptions = heimdall ? readHeimdallContractOptions(root) : {}
  if (protectedAccess && runtime.supportsAccessContracts !== true)
    throw new Error("installed TypeScript runtime does not support access contract metadata; run groot runtime update and npm ci")
  return runtime.exportContracts(operations, protectedAccess, name, accessOptions)
}
if (
  process.argv[1] &&
  fs.existsSync(process.argv[1]) &&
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
