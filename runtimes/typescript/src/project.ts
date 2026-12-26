import * as fs from "node:fs"
import * as path from "node:path"
import { parse } from "yaml"

export interface StartupOptions {
  readonly http: boolean
  readonly mcp: boolean
  readonly configDirectory: string
}
/** Select MCP stdio using the same boolean flag as the Go runtime. */
export function stdioEnabled(env: Readonly<Record<string, string | undefined>> = process.env): boolean {
  const value = env.GROOT_MCP_STDIO
  if (value === undefined || value === "") return env.GROOT_MCP_TRANSPORT === "stdio"
  if (["1", "t", "T", "true", "TRUE", "True"].includes(value)) return true
  if (["0", "f", "F", "false", "FALSE", "False"].includes(value)) return false
  throw new Error("invalid GROOT_MCP_STDIO")
}
/** Read project profile before building the application graph. */
export function startupOptions(
  file = "groot.yaml",
  env: Readonly<Record<string, string | undefined>> = process.env,
): StartupOptions {
  let project: any = {}
  try {
    if (fs.existsSync(file))
      project = parse(fs.readFileSync(file, "utf8")) ?? {}
  } catch {
    throw new Error("invalid groot.yaml")
  }
  if (!project || typeof project !== "object" || Array.isArray(project))
    throw new Error("invalid groot.yaml")
  function flag(name: string, value: unknown): boolean {
    const supplied = env[`GROOT_${name.toUpperCase()}_ENABLED`]
    if (supplied !== undefined) {
      if (supplied !== "true" && supplied !== "false")
        throw new Error(`invalid ${name} profile`)
      return supplied === "true"
    }
    if (value !== undefined && typeof value !== "boolean")
      throw new Error(`invalid ${name} profile`)
    return value ?? true
  }
  const configDirectory =
    env.GROOT_CONFIG_DIRECTORY ?? project.config?.directory ?? "config"
  if (
    typeof configDirectory !== "string" ||
    !configDirectory ||
    path.isAbsolute(configDirectory) ||
    configDirectory.split(/[\\/]/).some((part: string) => part === "..")
  )
    throw new Error("invalid configuration directory")
  const stdio = stdioEnabled(env)
  const mcp = flag("mcp", project.transports?.mcp?.enabled)
  if (stdio && !mcp) throw new Error("MCP transport is disabled")
  return Object.freeze({
    http: stdio ? false : flag("http", project.transports?.http?.enabled),
    mcp,
    configDirectory,
  })
}
