import * as Schema from "effect/Schema"

type Checks = { readonly min?: number; readonly max?: number; readonly minLength?: number; readonly maxLength?: number; readonly pattern?: string }
export type SchemaNode = ({ readonly kind: "string" | "number" | "integer" | "boolean" | "null" } | { readonly kind: "literal"; readonly values: readonly (string | number | boolean | null)[] } | { readonly kind: "record"; readonly fields: readonly { readonly name: string; readonly node: SchemaNode; readonly optional: boolean }[] } | { readonly kind: "array"; readonly element: SchemaNode } | { readonly kind: "union"; readonly members: readonly SchemaNode[] } | { readonly kind: "nullable"; readonly node: SchemaNode } | { readonly kind: "ref"; readonly name: string }) & { readonly checks?: Checks; readonly finite?: boolean }
/** Marks support for preserving finite numeric schemas during contract export. */
export const supportsFiniteSchemas = true
type SafeSchema = Schema.Top & Schema.Codec<unknown, unknown, never, never>
/** Materialize a closed data-only schema tree; no application module is imported. */
export function materializeSchema(node: SchemaNode, definitions: Readonly<Record<string, SchemaNode>> = {}): SafeSchema {
  const cache = new Map<string, SafeSchema>()
  let count = 0
  function build(value: SchemaNode, depth: number): SafeSchema {
    if (!value || typeof value !== "object" || depth > 64 || ++count > 4096) throw new Error("invalid schema tree")
    if (value.finite !== undefined && (value.kind !== "number" || value.finite !== true)) throw new Error("invalid finite schema")
    let result: Schema.Top
    switch (value.kind) {
      case "string": result = Schema.String; break
      case "number": result = value.finite ? Schema.Finite : Schema.Number; break
      case "integer": result = Schema.Int; break
      case "boolean": result = Schema.Boolean; break
      case "null": result = Schema.Null; break
      case "literal": if (!Array.isArray(value.values) || !value.values.length || value.values.some(v => v !== null && !["string", "number", "boolean"].includes(typeof v))) throw new Error("invalid schema literals"); result = Schema.Literals(value.values); break
      case "record": {
        if (!Array.isArray(value.fields)) throw new Error("invalid schema fields")
        const fields: Record<string, Schema.Top> = Object.create(null)
        for (const field of value.fields) {
          if (!field || typeof field.name !== "string" || !field.name || Object.hasOwn(fields, field.name) || typeof field.optional !== "boolean") throw new Error("invalid schema field")
          const child = build(field.node, depth + 1)
          fields[field.name] = field.optional ? Schema.optionalKey(child) : child
        }
        result = Schema.Struct(fields); break
      }
      case "array": result = Schema.Array(build(value.element, depth + 1)); break
      case "union": if (!Array.isArray(value.members) || !value.members.length) throw new Error("invalid schema union"); result = Schema.Union(value.members.map(member => build(member, depth + 1))); break
      case "nullable": result = Schema.NullOr(build(value.node, depth + 1)); break
      case "ref": {
        if (typeof value.name !== "string" || !/^[A-Za-z_][A-Za-z0-9_.-]{0,127}$/.test(value.name) || !Object.hasOwn(definitions, value.name)) throw new Error("unknown schema reference")
        let ref = cache.get(value.name)
        if (!ref) {
          const name = value.name
          let resolved: SafeSchema | undefined
          ref = Schema.suspend(() => resolved ??= build(definitions[name]!, depth + 1)) as SafeSchema
          cache.set(name, ref)
        }
        result = ref; break
      }
      default: throw new Error("unsupported schema kind")
    }
    const checks = value.checks
    if (checks) {
      if (typeof checks !== "object" || Object.keys(checks).some(key => !["min", "max", "minLength", "maxLength", "pattern"].includes(key))) throw new Error("invalid schema checks")
      if (checks.min !== undefined || checks.max !== undefined) {
        if (!["number", "integer"].includes(value.kind) || checks.min !== undefined && !Number.isFinite(checks.min) || checks.max !== undefined && !Number.isFinite(checks.max) || checks.min !== undefined && checks.max !== undefined && checks.min > checks.max) throw new Error("invalid numeric checks")
        let numeric = result as typeof Schema.Number
        if (checks.min !== undefined) numeric = numeric.check(Schema.isGreaterThanOrEqualTo(checks.min))
        if (checks.max !== undefined) numeric = numeric.check(Schema.isLessThanOrEqualTo(checks.max))
        result = numeric
      }
      if (checks.minLength !== undefined || checks.maxLength !== undefined || checks.pattern !== undefined) {
        if (!["string", "array"].includes(value.kind) || checks.minLength !== undefined && (!Number.isSafeInteger(checks.minLength) || checks.minLength < 0) || checks.maxLength !== undefined && (!Number.isSafeInteger(checks.maxLength) || checks.maxLength < 0) || checks.minLength !== undefined && checks.maxLength !== undefined && checks.minLength > checks.maxLength || checks.pattern !== undefined && (value.kind !== "string" || typeof checks.pattern !== "string" || checks.pattern.length > 512)) throw new Error("invalid length checks")
        if (value.kind === "array") {
          let array = result as Schema.$Array<SafeSchema>
          if (checks.minLength !== undefined) array = array.check(Schema.isMinLength(checks.minLength))
          if (checks.maxLength !== undefined) array = array.check(Schema.isMaxLength(checks.maxLength))
          result = array
        } else {
          let text = result as typeof Schema.String
          if (checks.minLength !== undefined) text = text.check(Schema.isMinLength(checks.minLength))
          if (checks.maxLength !== undefined) text = text.check(Schema.isMaxLength(checks.maxLength))
          if (checks.pattern !== undefined) { let regex: RegExp; try { regex = new RegExp(checks.pattern) } catch { throw new Error("invalid schema pattern") }; text = text.check(Schema.isPattern(regex)) }
          result = text
        }
      }
    }
    return result as SafeSchema
  }
  return build(node, 0)
}
