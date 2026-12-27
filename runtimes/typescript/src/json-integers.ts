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

function integerKeys(input: Schema.Top) {
  const ast = SchemaAST.toEncoded(input.ast)
  const keys = new Set<string>()
  if (ast._tag === "Objects") {
    for (const field of ast.propertySignatures) {
      if (typeof field.name === "string" && field.type._tag === "Number" &&
        field.type.checks?.some(check => check.annotations?.representation?.id === "effect/schema/isInt")) {
        keys.add(field.name)
      }
    }
  }
  return keys
}

function losesIntegerPrecision(value: number, source: string): boolean {
  return !Number.isFinite(value) || (Number.isInteger(value) && fractional(source))
}

/** Prepare a check for direct integer fields on a JSON request object. */
export function integerInput(input: Schema.Top): (body: string) => boolean {
  const keys = integerKeys(input)
  if (!keys.size) return () => true
  const inexact = Symbol("inexact integer")
  return body => {
    // Integer literals need only the normal Effect decoder. With a decimal
    // or exponent Node's reviver supplies the original JSON token, even for
    // escaped keys. Keep strings, unrelated fields and nested data intact.
    if (!/\d[.eE]/.test(body)) return true
    try {
      const object: unknown = JSON.parse(body, (key, value, context?: { source?: string }) =>
        keys.has(key) && typeof value === "number" && context?.source && losesIntegerPrecision(value, context.source)
          ? inexact : value)
      if (typeof object === "object" && object !== null) {
        for (const key of keys) {
          if (Object.hasOwn(object, key) && Reflect.get(object, key) === inexact) return false
        }
      }
    } catch {
      // The native decoder owns syntax errors and their public status.
    }
    return true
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
  const tools = new Map<string, Set<string>>()
  for (const [name, input] of inputs) {
    const keys = integerKeys(input)
    if (keys.size) tools.set(name, keys)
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
      const keys = tools.get(params.name)
      if (!keys) continue
      for (const key of keys) {
        const value = params.arguments[key]
        if (record(value) && inexact.has(value)) {
          // An encoded integer never accepts null. Let the real tool reject
          // the argument without inventing a price or changing its schema.
          params.arguments[key] = null
          changed = true
        }
      }
    }
    return changed ? JSON.stringify(parsed) : text
  }
}
