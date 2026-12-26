import { createHash, createHmac, timingSafeEqual } from "node:crypto"
import * as Effect from "effect/Effect"
import * as Result from "effect/Result"

/** Identity of an already-authorized stable query and projection. */
export interface ReadScope {
  readonly workspace: string
  readonly visibility: string
  readonly query: string
  readonly filter: string
  readonly version: string
}
function scopeKey(scope: ReadScope) {
  if (!scope.workspace || !scope.visibility || !scope.query || !scope.version) return undefined
  const identity = { Workspace: scope.workspace, Visibility: scope.visibility, Query: scope.query, Filter: scope.filter, Version: scope.version }
  // Match Go's canonical JSON text, including escape rules for HTML-sensitive characters.
  const encoded = JSON.stringify(identity).replace(/[<>&\u2028\u2029]/g, char => "\\u" + char.charCodeAt(0).toString(16).padStart(4, "0"))
  return "groot:read:v1:" + createHash("sha256").update(encoded).digest("hex")
}

export interface Cache<A, E = unknown, R = never> {
  get(key: string): Effect.Effect<A | undefined, E, R>
  put(key: string, value: A, ttlMilliseconds: number): Effect.Effect<void, E, R>
}
export interface ReadOptions {
  readonly ttlMilliseconds?: number
  readonly timeoutMilliseconds?: number
  readonly bypass?: boolean
}

/** Cache is optional and authorization precedes cache access. */
export function readThrough<A, E, R, CE, CR>(
  cache: Cache<A, CE, CR> | undefined, scope: ReadScope, options: ReadOptions, read: Effect.Effect<A, E, R>,
): Effect.Effect<A, E, R | CR> {
  const ttl = options.ttlMilliseconds
  const key = scopeKey(scope)
  if (!cache || options.bypass || !key || ttl === undefined || !Number.isSafeInteger(ttl) || ttl < 1) return read
  const timeout = options.timeoutMilliseconds ?? 50
  return Effect.gen(function* () {
    const cached = yield* Effect.result(cache.get(key).pipe(Effect.timeout(timeout)))
    if (Result.isSuccess(cached) && cached.success !== undefined) return cached.success
    const value = yield* read
    yield* Effect.ignore(cache.put(key, value, ttl).pipe(Effect.timeout(timeout)))
    return value
  })
}

export class InvalidCursor extends Error {
  constructor() { super("Invalid or expired read cursor") }
}

const tokenPart = /^[a-zA-Z0-9_-]+$/
const capacity = 1024

/** Authenticate a non-sensitive sort position against current visibility and version. */
export function cursorCodec(key: Uint8Array, ttlMilliseconds: number) {
  if (key.byteLength < 32 || !Number.isSafeInteger(ttlMilliseconds) || ttlMilliseconds < 1)
    throw new Error("Cursor requires at least 32 key bytes and a positive lifetime")
  const secret = Buffer.from(key)
  const sign = (data: Buffer) => createHmac("sha256", secret).update("groot/cursor/v1:").update(data).digest()
  return {
    encode(scope: ReadScope, position: string) {
      const identity = scopeKey(scope)
      if (!identity || !position || Buffer.byteLength(position) > capacity) throw new InvalidCursor()
      const data = Buffer.from(JSON.stringify({ s: identity, p: position, e: new Date(Date.now() + ttlMilliseconds).toISOString() }))
      return data.toString("base64url") + "." + sign(data).toString("base64url")
    },
    decode(scope: ReadScope, cursor: string) {
      const identity = scopeKey(scope)
      if (!identity || cursor.length > 9000) throw new InvalidCursor()
      const [body, signature, trailing] = cursor.split(".")
      if (!body || !signature || trailing !== undefined || !tokenPart.test(body) || !tokenPart.test(signature)) throw new InvalidCursor()
      const data = Buffer.from(body, "base64url")
      const tag = Buffer.from(signature, "base64url")
      if (tag.length !== 32 || body !== data.toString("base64url") || signature !== tag.toString("base64url") ||
          !timingSafeEqual(sign(data), tag)) throw new InvalidCursor()
      try {
        const payload: unknown = JSON.parse(data.toString("utf8"))
        if (typeof payload === "object" && payload !== null && "s" in payload && payload.s === identity &&
          "p" in payload && typeof payload.p === "string" && payload.p && Buffer.byteLength(payload.p) <= capacity &&
          "e" in payload && typeof payload.e === "string" && Date.parse(payload.e) > Date.now()) return payload.p
      } catch { /* Malformed payloads share one public error. */ }
      throw new InvalidCursor()
    },
  }
}
