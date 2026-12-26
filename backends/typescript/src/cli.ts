import { inspect } from "./inspect.ts"
try {
  const dir = process.argv[2]
  if (!dir) throw new Error("usage: cli.ts <project-directory>")
  process.stdout.write(JSON.stringify(inspect(dir)) + "\n")
} catch (error) {
  console.error(error instanceof Error ? error.message : error)
  process.exitCode = 1
}
