import * as fs from "node:fs"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import { nativeOperationDependencies } from "./access-dependencies.ts"
import { verifyWiring } from "./contracts-cli.ts"
import { model } from "./model-cli.ts"
import { readHeimdallAccess } from "./access-contract.ts"
import { customAccessOperations, nativeTransports } from "./native-transports.ts"

const unsupported = () => new Error("cannot safely determine native access operations; verify declarations and run groot wire")

/** Return the canonical operation IDs checked by the declared runtime hosts. */
export function accessOperations(project: string, requireHeimdall = false): string[] {
  const root = fs.realpathSync(path.resolve(project))
  if (requireHeimdall && !readHeimdallAccess(root)) throw new Error("an active Heimdall access policy is required")
  let custom: string[]
  try {
    const transports = nativeTransports(root)
    if (!transports) throw unsupported()
    custom = customAccessOperations(transports)
  } catch { throw unsupported() }
  verifyWiring(root)
  let projection: ReturnType<typeof model>
  try { projection = model(root, undefined, undefined, { builtInTransportsOnly: true }) } catch { throw unsupported() }
  const relevant = ["hosts", "operations", "routes", "tools", "requirements", "bindings"]
  if (projection.incomplete.some(section => relevant.includes(section)) ||
      projection.diagnostics.some(diagnostic => diagnostic.severity === "error")) throw unsupported()

  const dependencies = nativeOperationDependencies(root)
  const roots = new Set(dependencies.keys()), required = new Set(custom)
  for (const [id, transports] of dependencies) { required.add(id); for (const values of transports.values()) for (const value of values) required.add(value) }
  const projected = projection.operations.map(operation => String(operation.id)).sort()
  const computed = [...roots].sort()
  if (projected.length !== computed.length || projected.some((id, index) => id !== computed[index])) throw unsupported()
  return [...required].sort()
}

if (process.argv[1] && fs.existsSync(process.argv[1]) && fs.realpathSync(process.argv[1]) === fs.realpathSync(fileURLToPath(import.meta.url))) {
  try {
    if (!process.argv[2] || (process.argv[3] && process.argv[3] !== "--require-heimdall") || process.argv[4]) throw new Error("usage: access-operations-cli.ts ROOT [--require-heimdall]")
    process.stdout.write(JSON.stringify(accessOperations(process.argv[2], process.argv[3] === "--require-heimdall")) + "\n")
  } catch (error) {
    process.stderr.write((error instanceof Error ? error.message : "TypeScript access inventory failed") + "\n")
    process.exitCode = 1
  }
}
