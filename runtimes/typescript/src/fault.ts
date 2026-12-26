export interface Definition {
  readonly tag: string
  readonly code: string
  readonly category: "invalid" | "unavailable"
  readonly message: string
  readonly status: 400 | 503
}
export interface PublicFault {
  readonly code: string
  readonly message: string
  readonly status: number
  readonly outcome: "rejected" | "failed"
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
        (definition.category === "invalid"
          ? definition.status !== 400
          : definition.category !== "unavailable" || definition.status !== 503)
      )
        throw new Error("invalid or duplicate fault definition")
      tags.add(definition.tag)
      codes.add(definition.code)
      return Object.freeze({ ...definition })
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
        if (entry) return Object.freeze({ code: entry.code, message: entry.message, status: entry.status, outcome: entry.category === "invalid" ? "rejected" : "failed" })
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
