import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"

const slug = /^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/

type NativeRegistration = { feature: string; name: string; uses: string[]; controller?: string; transport: "http" | "mcp" }
interface NativeTransports {
  file: string
  source: ts.SourceFile
  arrays: Map<string, ts.ArrayLiteralExpression>
  registrations: NativeRegistration[]
  custom: Map<string, ts.Expression | undefined>
}

export function nativeTransports(root: string): NativeTransports | undefined {
  const file = path.join(root, "src/bootstrap/transports.ts")
  if (!fs.existsSync(file)) return undefined
  const source = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true)
  if ((source as ts.SourceFile & { parseDiagnostics?: readonly ts.Diagnostic[] }).parseDiagnostics?.length) throw new Error("invalid native transports source")
  const custom = new Map<string, ts.Expression | undefined>()
  const arrays = new Map<string, ts.ArrayLiteralExpression>(), registrations: NativeRegistration[] = []
  const imports = new Map<string, { feature: string; transport: string; file: string }>()
  for (const statement of source.statements) if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier)) {
    const match = /^\.\.\/modules\/([^/]+)\/adapters\/inbound\/(http|mcp)\/registrations\.js$/.exec(statement.moduleSpecifier.text)
    if (match && statement.importClause?.namedBindings && ts.isNamedImports(statement.importClause.namedBindings)) for (const item of statement.importClause.namedBindings.elements) if ((item.propertyName?.text ?? item.name.text) === "Registrations") imports.set(item.name.text, { feature: match[1]!, transport: match[2]!, file: path.join(root, "src/modules", match[1]!, "adapters/inbound", match[2]!, "registrations.ts") })
  }
  function parseEntries(elements: ts.NodeArray<ts.Expression>, transport: "http" | "mcp", owner?: string) {
    for (const entry of elements) {
      if (ts.isSpreadElement(entry) && ts.isIdentifier(entry.expression) && !owner) {
        const imported = imports.get(entry.expression.text)
        if (!imported || imported.transport !== transport || !fs.existsSync(imported.file)) throw new Error("unsupported native registration import")
        const module = ts.createSourceFile(imported.file, fs.readFileSync(imported.file, "utf8"), ts.ScriptTarget.Latest, true)
        const declarations = module.statements.filter(ts.isVariableStatement).filter(s => s.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword) && (s.declarationList.flags & ts.NodeFlags.Const)).flatMap(s => [...s.declarationList.declarations]).filter(d => ts.isIdentifier(d.name) && d.name.text === "Registrations")
        if (declarations.length !== 1) throw new Error("expected one exported module Registrations declaration")
        let initializer = declarations[0]!.initializer
        if (initializer && ts.isAsExpression(initializer)) initializer = initializer.expression
        if (!initializer || !ts.isArrayLiteralExpression(initializer)) throw new Error("unsupported module registrations")
        parseEntries(initializer.elements, transport, imported.feature); continue
      }
      if (!ts.isObjectLiteralExpression(entry)) throw new Error("unsupported native registration")
      const attrs = new Map<string, ts.Expression>()
      for (const prop of entry.properties) { if (!ts.isPropertyAssignment(prop) || !(ts.isIdentifier(prop.name) || ts.isStringLiteral(prop.name)) || attrs.has(prop.name.text)) throw new Error("unsupported native registration"); attrs.set(prop.name.text, prop.initializer) }
      if ([...attrs.keys()].some(key => !["feature", "name", "uses", "controller"].includes(key))) throw new Error("unsupported native registration field")
      const feature = attrs.get("feature"), name = attrs.get("name"), uses = attrs.get("uses"), controller = attrs.get("controller")
      if (!feature || !name || !uses || !ts.isStringLiteral(feature) || !slug.test(feature.text) || owner && owner !== feature.text || !ts.isStringLiteral(name) || !slug.test(name.text) || !ts.isArrayLiteralExpression(uses) || !uses.elements.length || uses.elements.some(e => !ts.isStringLiteral(e) || !/^[A-Z][A-Za-z0-9_]*$/.test(e.text)) || controller && (!ts.isStringLiteral(controller) || !/^[A-Z][A-Za-z0-9_]*$/.test(controller.text))) throw new Error("invalid native registration")
      const symbols = uses.elements.map(e => (e as ts.StringLiteral).text)
      if (new Set(symbols).size !== symbols.length || registrations.some(r => r.transport === transport && r.feature === feature.text && r.name === name.text)) throw new Error("duplicate native registration")
      registrations.push({ feature: feature.text, name: name.text, uses: symbols, ...(controller && ts.isStringLiteral(controller) ? { controller: controller.text } : {}), transport })
    }
  }
  const runtimeImports = new Map<string, string>()
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier) ||
      statement.moduleSpecifier.text !== "@groot/typescript-runtime" || statement.importClause?.isTypeOnly) continue
    const bindings = statement.importClause?.namedBindings
    if (!bindings || !ts.isNamedImports(bindings)) continue
    for (const item of bindings.elements)
      if (!item.isTypeOnly) runtimeImports.set(item.name.text, item.propertyName?.text ?? item.name.text)
  }
  const declarations = source.statements.filter(ts.isVariableStatement).filter(s => s.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword) && (s.declarationList.flags & ts.NodeFlags.Const)).flatMap(s => [...s.declarationList.declarations]).filter(d => ts.isIdentifier(d.name) && d.name.text === "Transports")
  if (declarations.length !== 1) throw new Error("expected one exported Transports declaration")
  const init = declarations[0]!.initializer
  if (!init || !ts.isCallExpression(init) || !ts.isPropertyAccessExpression(init.expression) || !ts.isIdentifier(init.expression.expression) || runtimeImports.get(init.expression.expression.text) !== "Groot" || init.expression.name.text !== "transports") throw new Error("unsupported native Transports declaration")
  for (const node of init.arguments) {
    if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression) || !ts.isIdentifier(node.expression.expression)) throw new Error("unsupported native transport declaration")
    const exported = runtimeImports.get(node.expression.expression.text)
    if (exported === "Custom") {
      const factory = node.expression.name.text
      if (!["transport", "authorized"].includes(factory) || node.arguments.length !== 2 ||
        !ts.isStringLiteral(node.arguments[0]!) || !slug.test(node.arguments[0]!.text) ||
        ts.isSpreadElement(node.arguments[1]!)) throw new Error("unsupported custom transport declaration")
      const target = unwrap(node.arguments[1]!)
      if (!ts.isIdentifier(target) && (factory !== "authorized" || !ts.isArrayLiteralExpression(target)))
        throw new Error("unsupported custom transport declaration")
      const name = node.arguments[0]!.text
      if (name.length > 64 || ["http", "mcp"].includes(name) || custom.has(name)) throw new Error("invalid or duplicate custom transport")
      custom.set(name, factory === "authorized" ? node.arguments[1] : undefined)
      continue
    }
    if ((exported !== "Http" && exported !== "Mcp") || node.expression.name.text !== "transport") throw new Error("unsupported native transport provider")
    const transport = exported.toLowerCase() as "http" | "mcp"
    if (arrays.has(transport) || node.arguments.length !== 1 || !ts.isArrayLiteralExpression(node.arguments[0]!)) throw new Error("unsupported native transport declaration")
    const array = node.arguments[0]!; arrays.set(transport, array); parseEntries(array.elements, transport)
  }
  return { file, source, arrays, registrations, custom }
}

const customOperation = /^operation:[a-z][a-z0-9-]{0,63}\/[a-z][a-z0-9-]{0,63}$/
const accessOperation = /^operation:[A-Za-z0-9_-]+(?:\/[A-Za-z0-9_.-]+)+$/
const routeMethods = new Set(["GET", "POST", "PUT", "PATCH", "DELETE"])
const reservedRoutes = ["/healthz", "/readyz", "/openapi.json", "/docs", "/mcp", "/.well-known/oauth-protected-resource"]

function unwrap(expression: ts.Expression): ts.Expression {
  while (ts.isAsExpression(expression) || ts.isParenthesizedExpression(expression) || ts.isSatisfiesExpression(expression))
    expression = expression.expression
  return expression
}

// Custom routes bypass the generated operation list. Recover their access
// requirements from the same declaration that supplies the runtime host.
export function customAccessOperations(declarations: NativeTransports): string[] {
  const ids = new Set<string>()
  const addresses = new Set<string>()
  for (const routes of declarations.custom.values()) {
    if (!routes) throw new Error("custom access requires an authorized transport")
    const list = customRouteList(declarations.source, unwrap(routes))
    if (!list) throw new Error("custom access requires a static route list")
    for (const entry of list.elements) {
      const route = unwrap(entry)
      if (!ts.isObjectLiteralExpression(route)) throw new Error("custom access requires literal route declarations")
      const fields = new Map<string, ts.Expression>()
      for (const property of route.properties) {
        if ((!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) ||
          !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) || fields.has(property.name.text) ||
          !["method", "path", "operation", "dependencies", "handler"].includes(property.name.text))
          throw new Error("unsupported custom route field")
        if (ts.isShorthandPropertyAssignment(property) && property.name.text !== "handler")
          throw new Error("custom access requires literal route fields")
        fields.set(property.name.text, ts.isPropertyAssignment(property) ? unwrap(property.initializer) : property.name)
      }
      const method = fields.get("method"), routePath = fields.get("path"), operation = fields.get("operation")
      if (!method || !ts.isStringLiteral(method) || !routeMethods.has(method.text) ||
        !routePath || !ts.isStringLiteral(routePath) || !routePath.text.startsWith("/") ||
        reservedRoutes.some(reserved => routePath.text === reserved || routePath.text.startsWith(reserved + "/")) ||
        !operation || !ts.isStringLiteral(operation) || !customOperation.test(operation.text) || !fields.has("handler"))
        throw new Error("custom access requires a static business route, canonical operation ID and handler")
      const address = method.text + " " + routePath.text
      if (addresses.has(address)) throw new Error("duplicate custom route")
      addresses.add(address)
      ids.add(operation.text)
      const dependencies = fields.get("dependencies")
      if (!dependencies) continue
      if (!ts.isArrayLiteralExpression(dependencies)) throw new Error("custom access requires a literal dependency list")
      for (const dependency of dependencies.elements) {
        if (!ts.isStringLiteral(dependency) || dependency.text.length > 160 || !accessOperation.test(dependency.text))
          throw new Error("custom access requires canonical dependency operation IDs")
        ids.add(dependency.text)
      }
    }
  }
  return [...ids]
}

function customRouteList(source: ts.SourceFile, value: ts.Expression): ts.ArrayLiteralExpression | undefined {
  if (ts.isArrayLiteralExpression(value)) return value
  if (!ts.isIdentifier(value)) return undefined
  const bindings = source.statements.filter(ts.isVariableStatement)
    .filter(statement => statement.declarationList.flags & ts.NodeFlags.Const &&
      !statement.modifiers?.some(modifier => modifier.kind === ts.SyntaxKind.ExportKeyword))
    .flatMap(statement => [...statement.declarationList.declarations])
    .filter(binding => ts.isIdentifier(binding.name) && binding.name.text === value.text && binding.pos < value.pos)
  const binding = bindings.length === 1 ? bindings[0] : undefined
  if (!binding?.initializer) return undefined
  const initializer = unwrap(binding.initializer)
  if (!ts.isArrayLiteralExpression(initializer)) return undefined
  // The const binding itself doesn't prevent mutation of the list or
  // its fields. Require the declaration and the constructor to be its
  // only references, so a named list behaves like an inline literal.
  let referencedElsewhere = false
  const visit = (node: ts.Node): void => {
    if (ts.isIdentifier(node) && node.text === value.text && node !== value && node !== binding.name)
      referencedElsewhere = true
    if (!referencedElsewhere) ts.forEachChild(node, visit)
  }
  visit(source)
  return referencedElsewhere ? undefined : initializer
}
