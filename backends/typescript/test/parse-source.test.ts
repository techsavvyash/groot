import assert from "node:assert/strict"
import { test } from "node:test"
import * as Effect from "effect/Effect"
import ts from "typescript"
import { parseSource } from "../src/index.ts"

test("parses a TypeScript function and preserves the parameter type", () => {
  const source = Effect.runSync(
    parseSource("shipping.ts", "export function quote(weight: number) { return weight * 2 }")
  )
  assert.equal(source.fileName, "shipping.ts")
  const declaration = source.statements[0]
  assert.ok(declaration && ts.isFunctionDeclaration(declaration))
  assert.equal(declaration.name?.text, "quote")
  assert.equal(declaration.parameters[0]?.type?.kind, ts.SyntaxKind.NumberKeyword)
})
