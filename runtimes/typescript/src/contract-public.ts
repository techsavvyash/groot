import * as Fault from "./fault.ts"

export interface PublicErrorContract {
  readonly code: string
  readonly kind: Fault.Definition["category"]
  readonly message: string
  readonly status: Fault.Definition["status"]
  readonly details?: Readonly<Record<string, Fault.DetailType>>
}

export function publicErrors(definitions: readonly Fault.Definition[], declared: readonly string[]): PublicErrorContract[] {
  const codes = Fault.declare(definitions, declared)
  return codes.map(code => {
    const entry = definitions.find(candidate => candidate.code === code)!
    return { code, kind: entry.category, message: entry.message, status: entry.status, ...(entry.details && Object.keys(entry.details).length ? { details: entry.details } : {}) }
  }).sort((a, b) => a.code < b.code ? -1 : a.code > b.code ? 1 : 0)
}

export interface AccessContractOptions {
  readonly publicOperations?: readonly string[]
  readonly sessionCookieName?: string
  readonly mcpResource?: string
}

const publicPolicy = Object.freeze({ scheme: "none", authorization: "public", discovery: "public" })
const accessPolicy = Object.freeze({ scheme: "bearer", authorization: "operation", discovery: "authorized" })

export function toolContractMeta(errors: readonly PublicErrorContract[], protectedAccess: boolean, operationId: string, options: AccessContractOptions = {}, dependencies: readonly string[] = []): Record<string, unknown> {
  return {
    "groot.dev/operationId": operationId,
    ...(errors.length ? { "groot.dev/errors": errors } : {}),
    ...(protectedAccess ? { "groot.dev/access": [operationId, ...dependencies].every(id => options.publicOperations?.includes(id)) ? publicPolicy : { ...accessPolicy, ...(options.mcpResource ? { resourceMetadata: new URL(options.mcpResource).origin + "/.well-known/oauth-protected-resource/mcp" } : {}) } } : {}),
  }
}

export function documentAccess(spec: Record<string, unknown>, options: AccessContractOptions = {}): Record<string, unknown> {
  const components = spec.components as Record<string, unknown> | undefined
  const securitySchemes = components?.securitySchemes as Record<string, unknown> | undefined
  return {
    ...spec,
    components: {
      ...components,
      securitySchemes: {
        ...securitySchemes,
        GrootBearer: { type: "http", scheme: "bearer", description: "Credentials evaluated by the application access policy" },
        ...(options.sessionCookieName ? { GrootSession: { type: "apiKey", in: "cookie", name: options.sessionCookieName } } : {}),
      },
    },
    security: [{ GrootBearer: [] }, ...(options.sessionCookieName ? [{ GrootSession: [] }] : [])],
    "x-groot-access": accessPolicy,
  }
}

const accessResponseSchema = Object.freeze({
  type: "object",
  required: ["code", "message"],
  properties: { code: { type: "string" }, message: { type: "string" } },
})

export function operationAccess(spec: Record<string, unknown>, isPublic = false, options: AccessContractOptions = {}): Record<string, unknown> {
  if (isPublic) return { ...spec, security: [], "x-groot-access": publicPolicy }
  const responses = spec.responses as Record<string, unknown> | undefined
  const response = (description: string) => ({
    description,
    content: { "application/json": { schema: accessResponseSchema } },
  })
  return {
    ...spec,
    security: [{ GrootBearer: [] }, ...(options.sessionCookieName ? [{ GrootSession: [] }] : [])],
    responses: {
      ...responses,
      "401": response("Authentication required"),
      "403": response("Access denied"),
      "503": responses?.["503"] ?? response("Access verification unavailable"),
    },
  }
}
