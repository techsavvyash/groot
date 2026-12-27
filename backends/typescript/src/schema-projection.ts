import type ts from "typescript"
import { publicStartupKeys } from "./startup-address.ts"
import { StaticTransportReader, type HandlerSchema, type SchemaNode, type StartupString } from "./transport-schema.ts"

type Row = Record<string, unknown>

function addressExpression(expression: StartupString): Row {
  if (typeof expression === "string") return { kind: "literal", value: expression }
  if ("config" in expression) return { kind: "config", key: expression.config }
  return { kind: "concat", parts: expression.concat.map(addressExpression) }
}

export function projectTransportSchemas(
  root: string, routes: Row[], tools: Row[], operations: Row[], errors: Row[], types: Row[],
  nativeHandlerContracts?: ReadonlySet<string>,
  typedHandlerContracts?: ReadonlySet<string>,
  program?: ts.Program,
  sharedReader?: StaticTransportReader,
) {
  const reader = sharedReader ?? new StaticTransportReader(root, program)
  if (sharedReader && program) reader.useProgram(program)
  const registrations = new Set<string>()
  const citedAddresses: StartupString[] = []
  const project = (row: Row, transport: "http" | "mcp") => {
    const [feature, name] = String(row.operationId).slice(10).split("/")
    if (!feature || !name) throw new Error("invalid native operation identity")
    const native = reader.read(feature, name, transport)
    if (typedHandlerContracts?.has(String(row.id)) && (!native?.input || !native.output)) {
      throw new Error(`Missing typed ${transport} contract for ${feature}/${name}. Restore Input and Output in src/modules/${feature}/adapters/inbound/${transport}/${name}.ts and run groot wire.`)
    }
    if (native && nativeHandlerContracts && !nativeHandlerContracts.has(String(row.id)))
      throw new Error(`Native ${transport} handler for ${feature}/${name} is not registered; declare its capability with --uses`)
    if (native?.input && native.output) {
      const projection = new SchemaProjection(String(row.moduleId), `${transport}-${name}`, native, types)
      row.inputTypeId = projection.emit(native.input, "input")
      row.outputTypeId = projection.emit(native.output, "output")
      const metadata = native.metadata
      if (metadata.method) row.method = metadata.method
      if (metadata.readOnly !== undefined) row.readOnly = metadata.readOnly
      if (metadata.path !== undefined) {
        row.path = addressExpression(metadata.path)
        citedAddresses.push(metadata.path)
      }
      if (metadata.toolName !== undefined) {
        row.name = addressExpression(metadata.toolName)
        citedAddresses.push(metadata.toolName)
      }
      if (metadata.summary) row.description = metadata.summary
    }
    if (native?.metadata.declaredErrors) {
        const faultIDs = native.metadata.declaredErrors.map(code => {
          const candidates = errors.filter(item => item.code === code && item.moduleId === row.moduleId)
          if (candidates.length !== 1) {
            const source = native.faultSource
            const location = source ? `${source.file}:${source.line}:${source.column}: ` : ""
            throw new Error(`GRT503 ${location}Operation declares a fault absent from its module catalog`)
          }
          return String(candidates[0]!.id)
        }).sort()
        row.errorIds = faultIDs
        const operation = operations.find(item => item.id === row.operationId)
        if (operation) operation.errorIds = [...new Set([
          ...(Array.isArray(operation.errorIds) ? operation.errorIds as string[] : []), ...faultIDs,
        ])].sort()
    }
    const expression = (transport === "http" ? row.path : row.name) as Row
    if (!expression) throw new Error(`${String(row.id)} does not have a static transport address`)
    const value = expression.kind === "literal" && typeof expression.value === "string"
      ? expression.value.replace(/\{[^}]+\}/g, "{}") : JSON.stringify(expression)
    const key = transport + "\x00" + String(row.method ?? "") + "\x00" + value
    if (registrations.has(key)) throw new Error(`duplicate native ${transport} registration`)
    registrations.add(key)
  }
  for (const route of routes) project(route, "http")
  for (const tool of tools) project(tool, "mcp")
  publicStartupKeys(root, citedAddresses)
  const referenced = new Set([...routes, ...tools].flatMap(row => [row.inputTypeId, row.outputTypeId]))
  // Remove starter wrapper records only when no generated registration still uses them.
  for (let index = types.length - 1; index >= 0; index--) {
    const row = types[index]!
    if (/\/wire\/Groot(?:Input|Output)$/.test(String(row.id)) && !referenced.has(row.id)) types.splice(index, 1)
  }
}

class SchemaProjection {
  private readonly moduleId: string
  private readonly prefix: string
  private readonly descriptor: HandlerSchema
  private readonly target: Row[]
  private readonly symbols = new Map<string, string>()
  constructor(moduleId: string, prefix: string, descriptor: HandlerSchema, target: Row[]) {
    this.moduleId = moduleId; this.prefix = prefix; this.descriptor = descriptor; this.target = target
  }

  emit(node: SchemaNode, key: string): string {
    const id = `type:${this.moduleId.slice(7)}/wire/${this.prefix}/${key}`
    const row: Row = { id, moduleId: this.moduleId, space: "wire", evidence: "declared" }
    this.target.push(row)
    if (node.checks) row.constraints = node.checks
    switch (node.kind) {
      case "string":
      case "number":
      case "boolean":
      case "integer":
        Object.assign(row, {kind:"scalar",representation:node.kind})
        break
      case "literal":
        Object.assign(row, {kind:node.values.length===1?"literal":"enum",values:node.values})
        break
      case "array":
        Object.assign(row,{kind:"list",elementTypeId:this.emit(node.element,key+"-item")})
        break
      case "nullable":
        Object.assign(row,{kind:"reference",nullable:true,baseTypeId:this.emit(node.node,key+"-nonnull")})
        break
      case "union":
        Object.assign(row,{kind:"union",memberTypeIds:node.members.map((member,index)=>this.emit(member,key+"-variant-"+index))})
        break
      case "record":
        Object.assign(row,{kind:"record",fields:node.fields.map((field,index)=>({
          name:field.name,optional:field.optional,nullable:this.isNullable(field.node,new Set()),
          typeId:this.emit(field.node,key+"-field-"+index),
        }))})
        break
      case "ref":
        Object.assign(row,{kind:"reference",baseTypeId:this.named(node.name)})
        break
    }
    return id
  }

  private named(name:string):string {
    const known=this.symbols.get(name)
    if (known) return known
    const key="definition-"+name
    this.symbols.set(name,`type:${this.moduleId.slice(7)}/wire/${this.prefix}/${key}`)
    const value=this.descriptor.definitions[name]
    if (!value) throw new Error("unknown native schema reference")
    return this.emit(value,key)
  }

  private isNullable(node:SchemaNode, visited:Set<string>):boolean {
    if (node.kind==="nullable") return true
    if (node.kind==="literal") return node.values.includes(null)
    if (node.kind==="union") return node.members.some(member=>this.isNullable(member,visited))
    if (node.kind==="ref" && !visited.has(node.name)) {
      visited.add(node.name)
      const target=this.descriptor.definitions[node.name]
      return !!target && this.isNullable(target,visited)
    }
    return false
  }
}
