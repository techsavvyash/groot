import { Context, Effect, Option } from "effect"
import { HttpEffect, HttpServerRequest, HttpServerResponse } from "effect/http"

export interface SessionCookie {
  readonly name: string
  readonly origins: readonly string[]
}

export interface MCPResource {
  readonly resource: string
  readonly authorizationServers: readonly string[]
  readonly scopesSupported?: readonly string[]
}

export interface TransportOptions {
  readonly sessionCookie?: SessionCookie
  readonly mcpResource?: MCPResource
}

export const metadataPath = "/.well-known/oauth-protected-resource/mcp"
export function metadataURL(resource: MCPResource): string {
  return new URL(resource.resource).origin + metadataPath
}

export function trusted(value: unknown, path?: string): value is string {
  if (typeof value !== "string" || value.length > 2048 || /[?#\\\s]/.test(value)) return false
  try {
    const url = new URL(value)
    if (url.port === "0" || url.hostname.length > 253 ||
        (!url.hostname.startsWith("[") && !url.hostname.split(".").every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label)))) return false
    return url.protocol === "https:" && !url.username && !url.password &&
      (path === undefined ? value === url.origin || value === url.href : value === url.origin + path)
  } catch { return false }
}

function list(values: readonly string[], valid: (value: string) => boolean): boolean {
  return Array.isArray(values) && values.length > 0 && values.every(value => typeof value === "string" && valid(value))
}

/** Copy public settings once. Discovery must never trust request host or forwarded headers. */
export function transportOptions(options: TransportOptions): TransportOptions {
  const { sessionCookie: cookie, mcpResource: resource } = options
  if (cookie !== undefined && (!cookie || typeof cookie.name !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(cookie.name) ||
      !list(cookie.origins, origin => trusted(origin, "")))) throw new Error("invalid session cookie or trusted origins")
  if (resource !== undefined && (!resource || !trusted(resource.resource, "/mcp") ||
      !list(resource.authorizationServers, value => trusted(value)) ||
      resource.scopesSupported !== undefined && (!Array.isArray(resource.scopesSupported) ||
        !resource.scopesSupported.every(value => typeof value === "string" && /^[\x21\x23-\x5B\x5D-\x7E]{1,128}$/.test(value)))))
    throw new Error("invalid MCP protected resource metadata")
  return Object.freeze({
    ...(cookie ? { sessionCookie: Object.freeze({ name: cookie.name, origins: Object.freeze([...cookie.origins]) }) } : {}),
    ...(resource ? { mcpResource: Object.freeze({
      resource: resource.resource, authorizationServers: Object.freeze([...resource.authorizationServers]),
      ...(resource.scopesSupported?.length ? { scopesSupported: Object.freeze([...resource.scopesSupported]) } : {}),
    }) } : {}),
  })
}

export function discovery(resource: MCPResource, method: string) {
  const headers = {
    "access-control-allow-origin": "*", "access-control-allow-methods": "GET, OPTIONS",
    "access-control-allow-headers": "Content-Type",
  }
  if (method !== "GET") return HttpServerResponse.empty({ status: method === "OPTIONS" ? 204 : 405, headers })
  return HttpServerResponse.jsonUnsafe({
    resource: resource.resource, authorization_servers: resource.authorizationServers,
    ...(resource.scopesSupported?.length ? { scopes_supported: resource.scopesSupported } : {}),
    bearer_methods_supported: ["header"],
  }, { headers })
}

type Headers = Readonly<Record<string, string | undefined>>
function trustedOrigin(cookie: SessionCookie, method: string, headers: Headers): boolean {
  if (headers["sec-fetch-site"]?.toLowerCase() === "cross-site") return false
  return headers.origin === undefined ? ["GET", "HEAD", "OPTIONS"].includes(method) : cookie.origins.includes(headers.origin)
}

/** Reject duplicate and ambiguous credentials. No fallback to the other source. */
export function cookieCredential(cookie: SessionCookie, method: string, headers: Headers): string | 401 | 403 {
  let value = ""
  for (const raw of (headers.cookie ?? "").split(";")) {
    const part = raw.trim(), equals = part.indexOf("=")
    const key = equals < 0 ? part : part.slice(0, equals)
    if (key.trim() !== cookie.name) continue
    if (value || key !== cookie.name || equals < 0 || equals === part.length - 1 || headers.authorization !== undefined) return 401
    value = part.slice(equals + 1)
    if (!/^[A-Za-z0-9_-]{1,128}$/.test(value)) return 401
  }
  return value && !trustedOrigin(cookie, method, headers) ? 403 : value
}

export class BrowserSession extends Context.Service<BrowserSession, { cookie: SessionCookie; handle: string }>()("groot/BrowserSession") {}

/** Read the presented cookie for refresh/logout. Its value is unverified on a public operation. */
export const sessionCookieHandle = Effect.map(Effect.serviceOption(BrowserSession), state =>
  Option.isSome(state) && state.value.handle ? state.value.handle : undefined)

/** Sign-in and refresh handlers issue host-only, secure cookies on success. An empty handle clears the cookie. */
export function setSessionCookie(handle: string): Effect.Effect<void, Error> {
  return Effect.gen(function* () {
    const state = yield* Effect.serviceOption(BrowserSession)
    const request = yield* Effect.serviceOption(HttpServerRequest.HttpServerRequest)
    if (Option.isNone(state) || Option.isNone(request) || !trustedOrigin(state.value.cookie, "POST", request.value.headers) ||
        typeof handle !== "string" || (handle !== "" && !/^[A-Za-z0-9_-]{1,128}$/.test(handle)))
      return yield* Effect.fail(new Error("cannot set session cookie"))
    const { name } = state.value.cookie
    const settings = { httpOnly: true, secure: true, path: "/", sameSite: "lax" as const }
    yield* HttpEffect.appendPreResponseHandler((_, response) => Effect.succeed(
      response.status >= 400 ? response : handle ? HttpServerResponse.setCookieUnsafe(response, name, handle, settings)
        : HttpServerResponse.expireCookieUnsafe(response, name, settings),
    )).pipe(Effect.provideService(HttpServerRequest.HttpServerRequest, request.value))
  })
}
