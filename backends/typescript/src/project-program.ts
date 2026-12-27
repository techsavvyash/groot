import * as path from "node:path"
import ts from "typescript"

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
