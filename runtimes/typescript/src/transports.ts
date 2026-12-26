export interface Registration { readonly feature: string; readonly name: string; readonly uses: readonly string[]; readonly controller?: string }
/** Native transport declarations for application bootstrap. */
export const Http = Object.freeze({ transport: (registrations: readonly Registration[] = []) => Object.freeze({ kind: "http" as const, registrations: Object.freeze([...registrations]) }) })
export const Mcp = Object.freeze({ transport: (registrations: readonly Registration[] = []) => Object.freeze({ kind: "mcp" as const, registrations: Object.freeze([...registrations]) }) })
