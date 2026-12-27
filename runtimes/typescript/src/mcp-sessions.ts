import { createHash } from "node:crypto"
import type { Principal } from "./access.ts"

export const maxHttpSessions = 10_000

// Scope the MCP protocol session to an already authenticated request. The
// transport must authenticate again on every request, including discovery.
export function sessionOwner(principal: Principal, handle?: string): string {
  return createHash("sha256")
    .update(JSON.stringify([principal.subject, principal.workspace, handle ?? null]))
    .digest("hex")
}

// Host-local and bounded like Effect's session registry. No identities,
// credentials, grants or authorization failures are cached here.
export class SessionOwners {
  readonly #entries = new Map<string, { owner: string; expires: number }>()
  readonly #capacity: number
  readonly #idleMs: number
  constructor(capacity = maxHttpSessions, idleMs = 30 * 60 * 1000) {
    this.#capacity = capacity
    this.#idleMs = idleMs
  }

  remember(id: string, owner: string, now = performance.now()): void {
    const current = this.#entries.get(id)
    if (current && current.owner !== owner) return
    this.#entries.delete(id)
    if (this.#entries.size >= this.#capacity) {
      const oldest = this.#entries.keys().next()
      if (!oldest.done) this.#entries.delete(oldest.value)
    }
    this.#entries.set(id, { owner, expires: now + this.#idleMs })
  }

  accepts(id: string, owner: string, now = performance.now()): boolean {
    const binding = this.#entries.get(id)
    if (!binding) return false
    if (binding.expires <= now) {
      this.#entries.delete(id)
      return false
    }
    if (binding.owner !== owner) return false
    this.remember(id, owner, now)
    return true
  }

  forget(id: string): void { this.#entries.delete(id) }
}
