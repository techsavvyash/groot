import * as Effect from "effect/Effect"
import ts from "typescript"

/** Parse one in-memory source file without loading a project or checking types. */
export function parseSource(fileName: string, text: string): Effect.Effect<ts.SourceFile> {
  return Effect.sync(() => ts.createSourceFile(fileName, text, ts.ScriptTarget.Latest))
}

export * from "./inspect.ts"
