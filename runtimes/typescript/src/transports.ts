import type * as Effect from "effect/Effect"
import type * as Layer from "effect/Layer"
import type * as HttpRouter from "effect/http/HttpRouter"
import type * as HttpServerResponse from "effect/http/HttpServerResponse"

export interface Registration { readonly feature: string; readonly name: string; readonly uses: readonly string[]; readonly controller?: string }
export const Http = Object.freeze({ transport: (registrations: readonly Registration[] = []) => Object.freeze({ kind: "http" as const, registrations: Object.freeze([...registrations]) }) })
export const Mcp = Object.freeze({ transport: (registrations: readonly Registration[] = []) => Object.freeze({ kind: "mcp" as const, registrations: Object.freeze([...registrations]) }) })
export interface CustomRoute { readonly method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE"; readonly path: `/${string}`; readonly operation: `operation:${string}`; readonly dependencies?: readonly `operation:${string}`[]; readonly handler: Effect.Effect<HttpServerResponse.HttpServerResponse, unknown> }
export interface CustomTransport { readonly kind: string; readonly layer?: Layer.Layer<never, never, HttpRouter.HttpRouter>; readonly routes?: readonly CustomRoute[] }
function validateKind(kind: string) { if (!/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(kind) || kind.length > 64 || kind === "http" || kind === "mcp") throw new Error("invalid custom transport name") }
/** Custom layers are local-only; use authorized routes when an access policy is installed. */
export const Custom = Object.freeze({
  transport: (kind: string, layer: NonNullable<CustomTransport["layer"]>): CustomTransport => { validateKind(kind); return Object.freeze({ kind, layer }) },
  authorized: (kind: string, routes: readonly CustomRoute[]): CustomTransport => {
    validateKind(kind)
    const names = new Set<string>()
    for (const route of routes) {
      if (!/^operation:[a-z][a-z0-9-]{0,63}\/[a-z][a-z0-9-]{0,63}$/.test(route.operation) || !route.path.startsWith("/") || names.has(`${route.method} ${route.path}`)) throw new Error("invalid custom route")
      names.add(`${route.method} ${route.path}`)
    }
    return Object.freeze({ kind, routes: Object.freeze(routes.map(route => Object.freeze({
      ...route, ...(route.dependencies ? { dependencies: Object.freeze([...route.dependencies]) } : {})
    }))) })
  }
})
