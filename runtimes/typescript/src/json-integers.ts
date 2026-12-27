import { SchemaAST, type Schema } from "effect"

// Native JSON decoding can turn 12.00000000000000001 into 12 before
// Schema.Int sees it. Check the original token only for integer fields.
function fractional(source: string): boolean {
  const [coefficient = "", exponent = "0"] = source.replace(/^-/, "").split(/[Ee]/)
  const point = coefficient.indexOf(".")
  const digits = coefficient.replace(".", "")
  let end = digits.length
  while (end && digits[end - 1] === "0") end--
  return end !== 0 && end > (point < 0 ? digits.length : point) + Number(exponent)
}

// Only follow statically unambiguous encoded shapes. Unions, index
// signatures, suspended recursive schemas and variadic suffixes are skipped.
type IntegerShape =
  | { kind: "integer" }
  | { kind: "object"; fields: Map<string, IntegerShape> }
  | { kind: "array"; elements: (IntegerShape | undefined)[]; rest?: IntegerShape }

function integerShape(input: Schema.Top): IntegerShape | undefined {
  const active = new Set<SchemaAST.AST>()
  function visit(ast: SchemaAST.AST, depth: number): IntegerShape | undefined {
    if (depth > 32 || active.has(ast)) return undefined
    if (ast._tag === "Number") return ast.checks?.some(check => check.annotations?.representation?.id === "effect/schema/isInt") ? { kind: "integer" } : undefined
    active.add(ast)
    try {
      if (ast._tag === "Objects") {
        const fields = new Map<string, IntegerShape>()
        for (const field of ast.propertySignatures) {
          if (typeof field.name !== "string") continue
          const shape = visit(field.type, depth + 1)
          if (shape) fields.set(field.name, shape)
        }
        return fields.size ? { kind: "object", fields } : undefined
      }
      if (ast._tag === "Arrays") {
        let ambiguousPosition = false
        const elements = ast.elements.map(element => {
          if (ast.rest.length && element.context?.isOptional) ambiguousPosition = true
          return ambiguousPosition ? undefined : visit(element, depth + 1)
        })
        // Optional leading tuple positions make rest positions ambiguous.
        const rest = ast.rest.length === 1 && !ast.elements.some(element => element.context?.isOptional)
          ? visit(ast.rest[0]!, depth + 1) : undefined
        return elements.some(Boolean) || rest ? { kind: "array", elements, ...(rest ? { rest } : {}) } : undefined
      }
      return undefined
    } finally { active.delete(ast) }
  }
  return visit(SchemaAST.toEncoded(input.ast), 0)
}

// Follow only paths selected by the schema, leaving other values untouched.
function replaceInexact(shape: IntegerShape, value: unknown, isInexact: (value: unknown) => boolean, onInexact?: (path: string) => void, path = ""): { value: unknown; changed: boolean } {
  if (shape.kind === "integer") {
    if (!isInexact(value)) return { value, changed: false }
    if (path && path !== "!" && path.length <= 160) onInexact?.(path)
    return { value: null, changed: true }
  }
  let changed = false
  if (shape.kind === "object" && record(value)) {
    for (const [key, child] of shape.fields) {
      if (!Object.hasOwn(value, key)) continue
      const result = replaceInexact(child, value[key], isInexact, onInexact, /^[A-Za-z_][A-Za-z0-9_-]*$/.test(key) && path !== "!" ? (path ? path + "." : "") + key : "!")
      if (result.changed) { value[key] = result.value; changed = true }
    }
  } else if (shape.kind === "array" && Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) {
      const child = i < shape.elements.length ? shape.elements[i] : shape.rest
      if (!child) continue
      const result = replaceInexact(child, value[i], isInexact, onInexact, path === "!" ? "!" : `${path}[${i}]`)
      if (result.changed) { value[i] = result.value; changed = true }
    }
  }
  return { value, changed }
}

function losesIntegerPrecision(value: number, source: string): boolean {
  return !Number.isFinite(value) || (Number.isInteger(value) && fractional(source))
}

/** Prepare a check for unambiguous integer fields in encoded JSON. */
export function integerInput(input: Schema.Top): (body: string) => boolean {
  const check = integerInputFields(input)
  return body => check(body).valid
}

export function integerInputFields(input: Schema.Top): (body: string) => { valid: boolean; fields: string[] } {
  const shape = integerShape(input)
  if (!shape) return () => ({ valid: true, fields: [] })
  const inexact = Symbol("inexact integer")
  return body => {
    if (!/\d[.eE]/.test(body)) return { valid: true, fields: [] }
    try {
      const object: unknown = JSON.parse(body, (_key, value, context?: { source?: string }) =>
        typeof value === "number" && context?.source && losesIntegerPrecision(value, context.source) ? inexact : value)
      const fields: string[] = []
      const result = replaceInexact(shape, object, value => value === inexact, path => { if (fields.length < 32) fields.push(path) })
      return { valid: !result.changed, fields }
    } catch {
      return { valid: true, fields: [] }
    }
  }
}

function record(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value)
}

// Supported by the required Node runtime. The package targets ES2023 types.
const rawNumber = (JSON as JSON & { rawJSON(source: string): object }).rawJSON

/** Make an unrepresentable integer fail native MCP validation after authorization.
 * Keep the original lexical form of every other number, especially RPC IDs. */
export function mcpIntegerGuard(inputs: ReadonlyMap<string, Schema.Top>): ((text: string) => string) | undefined {
  const tools = new Map<string, IntegerShape>()
  for (const [name, input] of inputs) {
    const shape = integerShape(input)
    if (shape) tools.set(name, shape)
  }
  if (!tools.size) return undefined
  return text => {
    if (!/\d[.eE]/.test(text)) return text
    const inexact = new WeakSet<object>()
    let parsed: unknown
    try {
      parsed = JSON.parse(text, (_key, value, context?: { source?: string }) => {
        if (typeof value !== "number" || !context?.source) return value
        const token = rawNumber(context.source)
        if (losesIntegerPrecision(value, context.source)) inexact.add(token)
        return token
      })
    } catch {
      // Leave malformed frames to the native JSON-RPC parser.
      return text
    }
    let changed = false
    for (const message of Array.isArray(parsed) ? parsed : [parsed]) {
      if (!record(message) || message.jsonrpc !== "2.0" || message.method !== "tools/call") continue
      const params = message.params
      if (!record(params) || typeof params.name !== "string" || !record(params.arguments)) continue
      const shape = tools.get(params.name)
      if (!shape) continue
      const result = replaceInexact(shape, params.arguments, value => record(value) && inexact.has(value))
      if (result.changed) changed = true
    }
    return changed ? JSON.stringify(parsed) : text
  }
}
