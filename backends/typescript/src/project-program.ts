import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"

// A dev revision under .groot/tmp/staging is a complete second copy of
// the application. Both IRs must discover declarations only in this tree.
export function* projectFiles(dir: string): Generator<string> {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      if (entry.name.toLowerCase() === ".groot" || ["node_modules", "dist", ".git"].includes(entry.name)) continue
      yield* projectFiles(path.join(dir, entry.name))
    } else if (entry.isFile()) {
      yield path.join(dir, entry.name)
    }
  }
}

// Share only within one read-only invocation. A changed source set or
// compiler options must select a separate TypeScript program.
export function projectProgram(parsed: ts.ParsedCommandLine, current?: ts.Program): ts.Program {
  const options = { ...parsed.options, noEmit: true }
  if (current && JSON.stringify(current.getCompilerOptions()) === JSON.stringify(options)) {
    const roots = parsed.fileNames.map(file => path.resolve(file)).sort()
    const shared = current.getRootFileNames().map(file => path.resolve(file)).sort()
    if (roots.length === shared.length && roots.every((file, index) => file === shared[index])) return current
  }
  return ts.createProgram(parsed.fileNames, options)
}
