import * as fs from "node:fs"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import { spawnSync } from "node:child_process"

const source = path.dirname(fileURLToPath(import.meta.url))
const packageVersion = (filename: string): string =>
  JSON.parse(fs.readFileSync(path.resolve(source, filename), "utf8")).version
const scripts = {
  inspect: "cli",
  config: "config-cli",
  model: "model-cli",
  check: "check-cli",
  contracts: "contracts-cli",
  "contracts-for-environment": "contracts-cli",
  "review-contracts": "review-contracts-cli",
  "access-operations": "access-operations-cli",
  "heimdall-operations": "access-operations-cli",
} as const
const protocolVersion = 1
const runtimeABI = (): number => JSON.parse(
  fs.readFileSync(path.resolve(source, "../../../runtimes/typescript/package.json"), "utf8"),
).grootRuntimeABI ?? 1

function main() {
  const [mode, operation, project, environment, extra] = process.argv.slice(2)
  if (mode === "handshake") {
    return {
      protocolVersion,
      runtimeABI: runtimeABI(),
      backend: "typescript",
      backendVersion: packageVersion("../package.json"),
      runtimeVersion: packageVersion("../../../runtimes/typescript/package.json"),
      nodeVersion: process.versions.node,
      irVersions: ["1.0", "2.0"],
      operations: Object.keys(scripts),
    }
  }
  if (mode !== "request" || !operation || !Object.hasOwn(scripts, operation) || !project ||
      extra !== undefined || (operation === "contracts-for-environment") !== Boolean(environment))
    throw new Error("invalid TypeScript backend protocol request")
  const script = scripts[operation as keyof typeof scripts]
  const args = [path.join(source, script + ".ts"), path.resolve(project)]
  if (operation === "heimdall-operations") args.push("--require-heimdall")
  if (environment !== undefined) args.push(environment)
  const result = spawnSync(process.execPath, args, {
    encoding: "utf8",
    maxBuffer: 32 * 1024 * 1024,
  })
  if (result.error || (result.status !== 0 && !(operation === "check" && result.stdout))) {
    const diagnostic = result.stderr?.trim() || "TypeScript backend request failed"
    return { protocolVersion, operation, error: diagnostic }
  }
  const payload: unknown = JSON.parse(result.stdout)
  // Keep backend stdout verbatim so declaration numbers never traverse a second
  // JavaScript serialization. The parse above only verifies a single JSON value.
  if (payload === null || typeof payload !== "object")
    throw new Error("invalid TypeScript backend payload")
  return { protocolVersion, operation, payload: result.stdout }
}

try {
  process.stdout.write(JSON.stringify(main()) + "\n")
} catch (error) {
  process.stderr.write(error instanceof Error ? error.message + "\n" : "TypeScript backend protocol failed\n")
  process.exitCode = 1
}
