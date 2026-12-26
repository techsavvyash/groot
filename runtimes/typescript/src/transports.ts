export interface Registration { readonly feature: string; readonly name: string; readonly uses: readonly string[]; readonly controller?: string }
/** Native transport declarations for application bootstrap. */
export const Http = Object.freeze({ transport: (registrations: readonly Registration[] = []) => Object.freeze({ kind: "http" as const, registrations: Object.freeze([...registrations]) }) })
export const Mcp = Object.freeze({ transport: (registrations: readonly Registration[] = []) => Object.freeze({ kind: "mcp" as const, registrations: Object.freeze([...registrations]) }) })

import type * as Layer from "effect/Layer"
import type * as HttpRouter from "effect/http/HttpRouter"
/** A custom host layer mounts routes and owns any scoped resources it acquires. */
export interface CustomTransport { readonly kind: string; readonly layer: Layer.Layer<never, never, HttpRouter.HttpRouter> }
export const Custom = Object.freeze({ transport: (kind: string, layer: CustomTransport["layer"]): CustomTransport => {
  if (!/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(kind) || kind === "http" || kind === "mcp") throw new Error("invalid custom transport name")
  return Object.freeze({ kind, layer })
} })
