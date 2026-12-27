import { Cause, Effect } from "effect"
import type { MCPGrant } from "./access.ts"
import { trusted, type MCPResource } from "./access-http.ts"

export interface MCPIntrospection {
  readonly issuer: string
  readonly endpoint: string
  readonly clientId: string
  readonly clientSecret: string
  readonly allowedClients: readonly string[]
  readonly scopePermissions: Readonly<Record<string, readonly string[]>>
}
export interface OAuthIdentity {
  readonly issuer: string
  readonly subject: string
  readonly clientId: string
  readonly scopes: readonly string[]
}
export interface LinkedSession {
  readonly sessionHandle: string
  readonly issuer: string
  readonly subject: string
  readonly workspace: string
}

const unauthenticated = () => ({ code: "unauthenticated" as const })
const unavailable = () => new Error("Access verification unavailable")
const scopePattern = /^[\x21\x23-\x5B\x5D-\x7E]{1,128}$/
const permissionPattern = /^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$/
const clean = (value: unknown, max: number): value is string => typeof value === "string" && value.length > 0 && value.length <= max && value.trim() === value && !/[\p{Cc}\p{Cs}]/u.test(value)
function record(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value)
}

// JSON.parse accepts repeated keys. Walk the already-parsed JSON grammar and
// compare decoded object names, so escaped duplicates are rejected as well.
function uniqueKeys(text: string): boolean {
  let index = 0
  const whitespace = () => { while (/\s/.test(text[index] ?? "") && index < text.length) index++ }
  const string = () => {
    const start = index++
    while (index < text.length) {
      if (text[index] === "\\") { index += 2; continue }
      if (text[index++] === '"') return JSON.parse(text.slice(start, index)) as string
    }
    throw new Error("invalid JSON")
  }
  const value = (depth: number): void => {
    if (depth > 64) throw new Error("invalid JSON")
    whitespace()
    if (text[index] === '"') { string(); return }
    if (text[index] === "{") {
      index++; whitespace(); const keys = new Set<string>()
      if (text[index] === "}") { index++; return }
      while (index < text.length) {
        whitespace(); if (text[index] !== '"') throw new Error("invalid JSON")
        const key = string(); if (keys.has(key)) throw new Error("duplicate key"); keys.add(key)
        whitespace(); if (text[index++] !== ":") throw new Error("invalid JSON")
        whitespace(); const valueStart = index
        value(depth + 1)
        if (depth === 0 && ["exp", "iat", "nbf"].includes(key) && !/^-?(?:0|[1-9]\d*)$/.test(text.slice(valueStart, index))) throw new Error("invalid numeric date")
        whitespace()
        if (text[index] === "}") { index++; return }
        if (text[index++] !== ",") throw new Error("invalid JSON")
      }
      throw new Error("invalid JSON")
    }
    if (text[index] === "[") {
      index++; whitespace(); if (text[index] === "]") { index++; return }
      while (index < text.length) {
        value(depth + 1); whitespace(); if (text[index] === "]") { index++; return }
        if (text[index++] !== ",") throw new Error("invalid JSON")
      }
      throw new Error("invalid JSON")
    }
    const match = /^(?:true|false|null|-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?)/.exec(text.slice(index))
    if (!match) throw new Error("invalid JSON")
    index += match[0].length
  }
  try { value(0); whitespace(); return index === text.length } catch { return false }
}

/** Construct an RFC 7662 verifier. Each invocation introspects and links anew. */
export function mcpIntrospector(resource: MCPResource, config: MCPIntrospection, link: (identity: OAuthIdentity) => Effect.Effect<LinkedSession, unknown>): (token: string, resource: string) => Effect.Effect<MCPGrant, unknown> {
  let snapshot: { resource: string; issuer: string; endpoint: string; clientId: string; clientSecret: string; clients: ReadonlySet<string>; mappings: ReadonlyMap<string, readonly string[]> }
  try {
    if (!resource || !trusted(resource.resource, "/mcp") || !Array.isArray(resource.authorizationServers) || !resource.authorizationServers.length || !resource.authorizationServers.every(server => trusted(server)) ||
        !config || !trusted(config.issuer) || !resource.authorizationServers.includes(config.issuer) || !trusted(config.endpoint) ||
        typeof config.clientId !== "string" || !/^[\x20-\x7e]{1,512}$/.test(config.clientId) || typeof config.clientSecret !== "string" || !/^[\x20-\x7e]{1,4096}$/.test(config.clientSecret) || !Array.isArray(config.allowedClients) || !config.allowedClients.length ||
        !config.allowedClients.every(client => clean(client, 512) && /^[\x20-\x7e]+$/.test(client)) || new Set(config.allowedClients).size !== config.allowedClients.length ||
        !record(config.scopePermissions) || !Object.keys(config.scopePermissions).length || typeof link !== "function" ||
        resource.scopesSupported !== undefined && (!Array.isArray(resource.scopesSupported) || !resource.scopesSupported.every(scope => typeof scope === "string" && scopePattern.test(scope)))) throw new Error("invalid")
    const mappings = new Map<string, readonly string[]>()
    for (const [scope, permissions] of Object.entries(config.scopePermissions)) {
      if (!scopePattern.test(scope) || resource.scopesSupported?.length && !resource.scopesSupported.includes(scope) || !Array.isArray(permissions) || !permissions.length ||
          permissions.some(permission => typeof permission !== "string" || permission.length > 128 || !permissionPattern.test(permission)) || new Set(permissions).size !== permissions.length) throw new Error("invalid")
      mappings.set(scope, Object.freeze([...permissions]))
    }
    snapshot = { resource: resource.resource, issuer: config.issuer, endpoint: config.endpoint, clientId: config.clientId, clientSecret: config.clientSecret, clients: new Set(config.allowedClients), mappings }
  } catch { throw new Error("Invalid MCP introspection configuration") }
  const encode = (value: string) => new URLSearchParams([["", value]]).toString().slice(1)
  const authorization = "Basic " + Buffer.from(encode(snapshot.clientId) + ":" + encode(snapshot.clientSecret), "utf8").toString("base64")
  return (token, target) => {
    if (typeof token !== "string" || token.length > 16384 || !/^[A-Za-z0-9._~+\/-]+=*$/.test(token) || target !== snapshot.resource) return Effect.fail(unauthenticated())
    const retrieve = Effect.tryPromise({
      try: async signal => {
        const response = await fetch(snapshot.endpoint, { method: "POST", redirect: "manual", signal,
          headers: { authorization, "cache-control": "no-store", "content-type": "application/x-www-form-urlencoded", accept: "application/json" },
          body: new URLSearchParams({ token, token_type_hint: "access_token" }).toString() })
        const declared = response.headers.get("content-length")
        if (response.status !== 200 || declared !== null && (!/^\d+$/.test(declared) || Number(declared) > 65536)) {
          await response.body?.cancel()
          throw unavailable()
        }
        if (!response.body) throw unavailable()
        const reader = response.body.getReader(), chunks: Uint8Array[] = []
        let size = 0
        try {
          while (true) {
            const result = await reader.read()
            if (result.done) break
            size += result.value.byteLength
            if (size > 65536) { await reader.cancel(); throw unavailable() }
            chunks.push(result.value)
          }
        } finally { reader.releaseLock() }
        return Buffer.concat(chunks)
      },
      catch: () => unavailable(),
    })
    const verified = Effect.flatMap(retrieve, bytes => {
      let claims: unknown
      try { const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes); claims = JSON.parse(text); if (!uniqueKeys(text)) return Effect.fail(unauthenticated()) } catch { return Effect.fail(unauthenticated()) }
      if (!record(claims)) return Effect.fail(unauthenticated())
      const now = Math.floor(Date.now() / 1000)
      const audience = claims.aud
      if (claims.active !== true || claims.iss !== snapshot.issuer || !(audience === snapshot.resource || Array.isArray(audience) && audience.length > 0 && audience.every(value => clean(value, 2048)) && audience.includes(snapshot.resource)) ||
          !clean(claims.sub, 1024) || !clean(claims.client_id, 512) || !snapshot.clients.has(claims.client_id) || typeof claims.token_type !== "string" || claims.token_type.toLowerCase() !== "bearer" ||
          typeof claims.exp !== "number" || !Number.isSafeInteger(claims.exp) || claims.exp <= now ||
          [claims.iat, claims.nbf].some(value => value !== undefined && (typeof value !== "number" || !Number.isSafeInteger(value) || value > now)) ||
          Object.hasOwn(claims, "cnf") || claims.token_use !== undefined && claims.token_use !== "access") return Effect.fail(unauthenticated())
      if (claims.scope !== undefined && (typeof claims.scope !== "string" || !claims.scope || !claims.scope.split(" ").every(value => scopePattern.test(value)))) return Effect.fail(unauthenticated())
      const scopes = Object.freeze(claims.scope === undefined ? [] : [...new Set((claims.scope as string).split(" "))])
      const identity: OAuthIdentity = Object.freeze({ issuer: snapshot.issuer, subject: claims.sub, clientId: claims.client_id, scopes })
      const permissions = [...new Set(scopes.flatMap(scope => snapshot.mappings.get(scope) ?? []))].sort()
      const expires = claims.exp
      return Effect.flatMap(Effect.suspend(() => link(identity)).pipe(Effect.catchCause(cause => {
        if (Cause.hasInterruptsOnly(cause)) return Effect.interrupt
        const failure = cause.reasons.find(reason => reason._tag === "Fail")
        return Effect.fail(failure && failure.error && typeof failure.error === "object" && "code" in failure.error && failure.error.code === "unauthenticated" ? unauthenticated() : unavailable())
      })), linked => {
        if (expires <= Math.floor(Date.now() / 1000) || !linked || !clean(linked.issuer, 2048) || !clean(linked.subject, 1024) || typeof linked.sessionHandle !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(linked.sessionHandle) || linked.sessionHandle === token || typeof linked.workspace !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(linked.workspace)) return Effect.fail(unauthenticated())
        return Effect.succeed({ sessionHandle: linked.sessionHandle, issuer: linked.issuer, subject: linked.subject, workspace: linked.workspace, permissions })
      })
    })
    const safe = verified.pipe(Effect.catchCause(cause => {
      if (Cause.hasInterruptsOnly(cause)) return Effect.interrupt
      const failure = cause.reasons.find(reason => reason._tag === "Fail")
      return Effect.fail(failure && failure.error && typeof failure.error === "object" && "code" in failure.error && failure.error.code === "unauthenticated" ? unauthenticated() : unavailable())
    }))
    return Effect.timeoutOrElse(safe, { duration: 5000, orElse: () => Effect.fail(unavailable()) })
  }
}
