import * as Fault from "./fault.ts"

export interface PublicErrorContract {
  readonly code: string
  readonly kind: Fault.Definition["category"]
  readonly message: string
  readonly status: Fault.Definition["status"]
}

export function publicErrors(definitions: readonly Fault.Definition[], declared: readonly string[]): PublicErrorContract[] {
  const codes = Fault.declare(definitions, declared)
  return codes.map(code => {
    const entry = definitions.find(candidate => candidate.code === code)!
    return { code, kind: entry.category, message: entry.message, status: entry.status }
  }).sort((a, b) => a.code < b.code ? -1 : a.code > b.code ? 1 : 0)
}

const accessPolicy = Object.freeze({ scheme: "bearer", authorization: "operation", discovery: "authorized" })

export function toolContractMeta(errors: readonly PublicErrorContract[], protectedAccess: boolean): Record<string, unknown> | undefined {
  if (!errors.length && !protectedAccess) return undefined
  return {
    ...(errors.length ? { "groot.dev/errors": errors } : {}),
    ...(protectedAccess ? { "groot.dev/access": accessPolicy } : {}),
  }
}

export function documentAccess(spec: Record<string, unknown>): Record<string, unknown> {
  const components = spec.components as Record<string, unknown> | undefined
  const securitySchemes = components?.securitySchemes as Record<string, unknown> | undefined
  return {
    ...spec,
    components: {
      ...components,
      securitySchemes: {
        ...securitySchemes,
        GrootBearer: { type: "http", scheme: "bearer", description: "Credentials evaluated by the application access policy" },
      },
    },
    security: [{ GrootBearer: [] }],
    "x-groot-access": accessPolicy,
  }
}

const accessResponseSchema = Object.freeze({
  type: "object",
  required: ["code", "message"],
  properties: { code: { type: "string" }, message: { type: "string" } },
})

export function operationAccess(spec: Record<string, unknown>): Record<string, unknown> {
  const responses = spec.responses as Record<string, unknown> | undefined
  const response = (description: string) => ({
    description,
    content: { "application/json": { schema: accessResponseSchema } },
  })
  return {
    ...spec,
    responses: {
      ...responses,
      "401": response("Authentication required"),
      "403": response("Access denied"),
      "503": responses?.["503"] ?? response("Access verification unavailable"),
    },
  }
}
