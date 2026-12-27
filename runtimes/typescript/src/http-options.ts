import type { RequestLimits } from "./access.ts"
import { trusted } from "./access-http.ts"

/** Explicit browser origins and response behavior for the web HTTP host. */
export interface HttpCors {
  readonly allowedOrigins: readonly string[]
  readonly allowedMethods?: readonly string[] | undefined
  readonly allowedHeaders?: readonly string[] | undefined
  readonly exposedHeaders?: readonly string[] | undefined
  readonly allowCredentials?: boolean | undefined
  readonly maxAgeSeconds?: number | undefined
}

export interface CorsSnapshot {
  readonly origins: ReadonlySet<string>
  readonly methods: ReadonlySet<string>
  readonly headers: ReadonlySet<string>
  readonly exposedHeaders: readonly string[]
  readonly allowCredentials: boolean
  readonly maxAgeSeconds: number
}

const token = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/
const defaultMethods = ["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"] as const
const corsKeys = [
  "allowedOrigins", "allowedMethods", "allowedHeaders", "exposedHeaders",
  "allowCredentials", "maxAgeSeconds",
]

function names(value: unknown, upper = false): string[] {
  if (!Array.isArray(value) || value.length > 64 || value.some(entry =>
    typeof entry !== "string" || entry.length > 128 || !token.test(entry) || entry === "*"))
    throw new Error("invalid CORS configuration")
  if (upper && value.some((entry: string) => entry !== entry.toUpperCase()))
    throw new Error("invalid CORS configuration")
  const result = value.map((entry: string) => upper ? entry : entry.toLowerCase())
  if (new Set(result).size !== result.length) throw new Error("invalid CORS configuration")
  return result
}

/** Validate and snapshot once; no response headers depend on mutable config. */
export function corsSnapshot(config: HttpCors | undefined, production: boolean): CorsSnapshot | undefined {
  if (config === undefined) return undefined
  if (!config || typeof config !== "object" || Object.keys(config).some(key => !corsKeys.includes(key)) ||
      !Array.isArray(config.allowedOrigins) || !config.allowedOrigins.length || config.allowedOrigins.length > 64 ||
      config.allowCredentials !== undefined && typeof config.allowCredentials !== "boolean" ||
      config.maxAgeSeconds !== undefined &&
        (!Number.isSafeInteger(config.maxAgeSeconds) || config.maxAgeSeconds < 0 || config.maxAgeSeconds > 86400))
    throw new Error("invalid CORS configuration")

  const origins = new Set<string>()
  for (const origin of config.allowedOrigins) {
    if (typeof origin !== "string" || origin.length > 2048 || /[?#\\\s]/.test(origin))
      throw new Error("invalid CORS configuration")
    let url: URL
    try { url = new URL(origin) } catch { throw new Error("invalid CORS configuration") }
    const loopback = url.hostname === "localhost" || url.hostname === "[::1]" || /^127(?:\.\d{1,3}){3}$/.test(url.hostname)
    const local = !production && url.protocol === "http:" && loopback && url.port !== "0" &&
      url.origin === origin && !url.username && !url.password
    if (!(trusted(origin, "") || local) || origins.has(origin)) throw new Error("invalid CORS configuration")
    origins.add(origin)
  }

  const allowedMethods = config.allowedMethods === undefined ? [...defaultMethods] : names(config.allowedMethods, true)
  if (!allowedMethods.length) throw new Error("invalid CORS configuration")
  const allowedHeaders = config.allowedHeaders === undefined
    ? ["authorization", "content-type", "x-groot-workspace"]
    : names(config.allowedHeaders)
  const exposedHeaders = config.exposedHeaders === undefined ? [] : names(config.exposedHeaders)
  return {
    origins,
    methods: new Set(allowedMethods),
    headers: new Set(allowedHeaders),
    exposedHeaders: Object.freeze(exposedHeaders),
    allowCredentials: config.allowCredentials ?? false,
    maxAgeSeconds: config.maxAgeSeconds ?? 0,
  }
}

/** Validate and copy route limits before acquiring application dependencies. */
export function routeLimitsSnapshot(value: Readonly<Record<string, RequestLimits>> | undefined) {
  if (value === undefined) return undefined
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid HTTP route limits")
  const result: Record<string, RequestLimits> = Object.create(null)
  for (const [key, entry] of Object.entries(value)) {
    if (!/^(?:GET|HEAD|POST|PUT|PATCH|DELETE) \/[^\s]*$/.test(key) ||
        !entry || typeof entry !== "object" || Array.isArray(entry) ||
        Object.keys(entry).some(name => name !== "bodyBytes" && name !== "requestTimeoutMs"))
      throw new Error("invalid HTTP route limit")
    for (const limit of [entry.bodyBytes, entry.requestTimeoutMs]) {
      if (limit !== undefined && (typeof limit !== "number" || !Number.isSafeInteger(limit) || limit <= 0))
        throw new Error("invalid HTTP route limit")
    }
    result[key] = Object.freeze({ ...entry })
  }
  return Object.freeze(result)
}
