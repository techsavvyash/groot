import * as fs from "node:fs"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import ts from "typescript"
import { check } from "./check-cli.ts"
import { renderContracts, verifyWiring } from "./contracts-cli.ts"
import { model } from "./model-cli.ts"
import { projectProgram } from "./project-program.ts"
import { StaticTransportReader } from "./transport-schema.ts"

/** One read-only review of a single, already wired source phase. */
export async function reviewContracts(project: string) {
  const root = fs.realpathSync(path.resolve(project))
  verifyWiring(root)
  const read = ts.readConfigFile(path.join(root, "tsconfig.json"), ts.sys.readFile)
  if (read.error) throw new Error("invalid TypeScript project configuration")
  const parsed = ts.parseJsonConfigFileContent(read.config, ts.sys, root)
  if (parsed.errors.length) throw new Error("invalid TypeScript project configuration")
  const program = projectProgram(parsed)
  const reader = new StaticTransportReader(root, program)
  const projected = model(root, program, reader)
  const diagnostics = check(root, program)
  const contracts = await renderContracts(root, "", { projected, reader })
  return { model: projected, diagnostics, contracts, wiringChecked: true as const }
}

if (process.argv[1] && fs.existsSync(process.argv[1]) && fs.realpathSync(process.argv[1]) === fs.realpathSync(fileURLToPath(import.meta.url))) {
  try {
    if (!process.argv[2] || process.argv[3]) throw new Error("usage: review-contracts-cli.ts ROOT")
    process.stdout.write(JSON.stringify(await reviewContracts(process.argv[2])) + "\n")
  } catch (error) {
    process.stderr.write((error instanceof Error ? error.message : "TypeScript review failed") + "\n")
    process.exitCode = 1
  }
}
