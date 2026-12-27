export type DetailType = "string" | "boolean" | "number" | "integer"
export interface Definition {
  readonly tag: string
  readonly code: string
  readonly category: "invalid" | "unavailable" | "not_found" | "conflict" | "precondition_failed"
  readonly message: string
  readonly status: 400 | 404 | 409 | 412 | 503
  readonly details?: Readonly<Record<string, DetailType>>
}
export interface PublicFault {
  readonly code: string
  readonly message: string
  readonly status: number
  readonly outcome: "rejected" | "failed"
  readonly details?: Readonly<Record<string, string | number | boolean>>
}
const fallback: PublicFault = Object.freeze({
  code: "groot.internal",
  message: "Internal error",
  status: 500,
  outcome: "failed",
})
/** Create a closed, immutable catalog; duplicate codes and tags are rejected. */
export function catalog(
  definitions: readonly Definition[],
): readonly Definition[] {
  const tags = new Set<string>(),
    codes = new Set<string>()
  return Object.freeze(
    definitions.map((definition) => {
      if (
        !/^[A-Z][A-Za-z0-9_]*$/.test(definition.tag) ||
        definition.code.length > 80 || definition.code.startsWith("groot.") ||
        !/^[a-z][a-z0-9_-]*(?:\.[a-z][a-z0-9_-]*)+$/.test(definition.code) ||
        !definition.message.trim() || definition.message.length > 512 || /[\x00-\x1f\x7f]/.test(definition.message) || definition.code.startsWith("groot.") ||
        tags.has(definition.tag) ||
        codes.has(definition.code) ||
        !Object.hasOwn({ invalid: 400, unavailable: 503, not_found: 404, conflict: 409, precondition_failed: 412 }, definition.category) ||
        ({ invalid: 400, unavailable: 503, not_found: 404, conflict: 409, precondition_failed: 412 } as Record<string, number>)[definition.category] !== definition.status ||
        (definition.details !== undefined && (typeof definition.details !== "object" || definition.details === null || Array.isArray(definition.details) || (Object.keys(definition.details).length > 16 || Object.entries(definition.details).some(([name, type]) => !/^[a-z][A-Za-z0-9_]{0,63}$/.test(name) || !["string", "boolean", "number", "integer"].includes(type)))))
      )
        throw new Error("invalid or duplicate fault definition")
      tags.add(definition.tag)
      codes.add(definition.code)
      return Object.freeze({ ...definition, ...(definition.details ? { details: Object.freeze({ ...definition.details }) } : {}) })
    }),
  )
}
/** Only explicitly declared catalog entries cross a transport boundary. */
export function classify(error: unknown, definitions: readonly Definition[], declared: readonly string[]): PublicFault {
  try {
    const visited = new Set<object>()
    let current = error
    while (current && typeof current === "object" && !visited.has(current) && visited.size < 32) {
      visited.add(current)
      if ("_tag" in current && typeof current._tag === "string") {
        const tag = current._tag
        const entry = definitions.find(definition => definition.tag === tag)
        if (entry && !declared.includes(entry.code)) return fallback
        if (entry) {
          const details: Record<string, string | number | boolean> = Object.create(null)
          const schema = Object.entries(entry.details ?? {})
          const attached = Object.getOwnPropertyDescriptor(current, "details")
          if (schema.length && (!attached || !attached.enumerable || !("value" in attached) || attached.value === undefined || attached.value === null)) return fallback
          if (attached && (!attached.enumerable || !("value" in attached))) return fallback
          if (attached && attached.value !== undefined && attached.value !== null) {
            const values = attached.value
            if (typeof values !== "object" || Array.isArray(values) || !schema.length || Object.keys(values).length !== schema.length) return fallback
            for (const [name, type] of schema) {
              const descriptor = Object.getOwnPropertyDescriptor(values, name)
              if (!descriptor || !descriptor.enumerable || !("value" in descriptor)) return fallback
              const value: unknown = descriptor.value
              if (type === "integer" ? typeof value !== "number" || !Number.isSafeInteger(value) : type === "number" ? typeof value !== "number" || !Number.isFinite(value) : typeof value !== type) return fallback
              if (typeof value === "string" && (Buffer.byteLength(value, "utf8") > 512 || /[\x00-\x1f\x7f]/.test(value))) return fallback
              details[name] = value as string | number | boolean
            }
          }
          return Object.freeze({ code: entry.code, message: entry.message, status: entry.status, outcome: entry.category === "unavailable" ? "failed" : "rejected", ...(Object.keys(details).length ? { details: Object.freeze(details) } : {}) })
        }
      }
      current = "cause" in current ? current.cause : undefined
    }
  } catch { /* Never expose an exception while classifying a failure. */ }
  return fallback
}

/** Validate an operation's explicit public error codes against its module catalog. */
export function declare(
  definitions: readonly Definition[],
  codes: readonly string[],
): readonly string[] {
  const validated = catalog(definitions)
  if (
    new Set(codes).size !== codes.length ||
    codes.some((code) => !validated.some((entry) => entry.code === code))
  )
    throw new Error("unknown or duplicate declared fault code")
  return Object.freeze([...codes])
}
