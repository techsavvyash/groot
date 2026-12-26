import * as fs from "node:fs"
import * as path from "node:path"
import { spawnSync } from "node:child_process"
import { fileURLToPath, pathToFileURL } from "node:url"
import { createRequire } from "node:module"
import * as Effect from "effect/Effect"
import { model } from "./model-cli.ts"

/** Export generated native contracts without importing application modules. */
export async function contracts(root: string) {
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
  const projected = model(root)
  const operationIds = new Set(projected.operations.map((op) => op.id))
  const routes = new Set(projected.routes.map((route) => route.id)),
    tools = new Set(projected.tools.map((tool) => tool.id))
  if (
    metadata.some(
      (x) =>
        !operationIds.has(`operation:${x.feature}/${x.name}`) ||
        routes.has(`route:${x.feature}/${x.name}`) !== x.http ||
        tools.has(`tool:${x.feature}/${x.name}`) !== x.mcp,
    ) ||
    operationIds.size !== metadata.length
  )
    throw new Error("unsupported dynamic native registration")
  const host = new Map(projected.hosts.map((item) => [item.id, item.enabled]))
  const operations = metadata.map((x) => ({
    feature: x.feature,
    name: x.name,
    http: x.http && host.get("host:http") === true,
    mcp: x.mcp && host.get("host:mcp") === true,
    execute: Effect.succeed,
  }))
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
  )) as { exportContracts?: (operations: readonly unknown[]) => { openapi: { paths: Record<string, unknown> }; tools: { tools: { name: string }[] } } }
  if (typeof runtime.exportContracts !== "function")
    throw new Error(
      "installed TypeScript runtime does not support contract export",
    )
  return runtime.exportContracts(operations)
}
if (
  process.argv[1] &&
  fs.realpathSync(process.argv[1]) ===
    fs.realpathSync(fileURLToPath(import.meta.url))
) {
  try {
    if (!process.argv[2]) throw new Error("usage: contracts-cli.ts ROOT")
    process.stdout.write(
      JSON.stringify(await contracts(process.argv[2])) + "\n",
    )
  } catch (error) {
    console.error(error instanceof Error ? error.message : error)
    process.exitCode = 1
  }
}
