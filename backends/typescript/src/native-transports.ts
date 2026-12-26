import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"

const slug = /^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/

type NativeRegistration = { feature: string; name: string; uses: string[]; controller?: string; transport: "http" | "mcp" }
export function nativeTransports(root: string): { file: string; source: ts.SourceFile; arrays: Map<string, ts.ArrayLiteralExpression>; registrations: NativeRegistration[]; custom: string[] } | undefined {
  const file = path.join(root, "src/bootstrap/transports.ts")
  if (!fs.existsSync(file)) return undefined
  const source = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true)
  if ((source as ts.SourceFile & { parseDiagnostics?: readonly ts.Diagnostic[] }).parseDiagnostics?.length) throw new Error("invalid native transports source")
  const custom: string[] = []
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
  for (const statement of source.statements) if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier) && statement.moduleSpecifier.text === "@groot/typescript-runtime" && statement.importClause?.namedBindings && ts.isNamedImports(statement.importClause.namedBindings)) for (const item of statement.importClause.namedBindings.elements) runtimeImports.set(item.name.text, item.propertyName?.text ?? item.name.text)
  const declarations = source.statements.filter(ts.isVariableStatement).filter(s => s.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword) && (s.declarationList.flags & ts.NodeFlags.Const)).flatMap(s => [...s.declarationList.declarations]).filter(d => ts.isIdentifier(d.name) && d.name.text === "Transports")
  if (declarations.length !== 1) throw new Error("expected one exported Transports declaration")
  const init = declarations[0]!.initializer
  if (!init || !ts.isCallExpression(init) || !ts.isPropertyAccessExpression(init.expression) || !ts.isIdentifier(init.expression.expression) || runtimeImports.get(init.expression.expression.text) !== "Groot" || init.expression.name.text !== "transports") throw new Error("unsupported native Transports declaration")
  for (const node of init.arguments) {
    if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression) || !ts.isIdentifier(node.expression.expression)) throw new Error("unsupported native transport declaration")
    const exported = runtimeImports.get(node.expression.expression.text)
    if (exported === "Custom") {
      if (!["transport", "authorized"].includes(node.expression.name.text) || node.arguments.length !== 2 || !ts.isStringLiteral(node.arguments[0]!) || !slug.test(node.arguments[0]!.text) || !ts.isIdentifier(node.arguments[1]!)) throw new Error("unsupported custom transport declaration")
      const name = node.arguments[0]!.text
      if (name.length > 64 || ["http", "mcp"].includes(name) || custom.includes(name)) throw new Error("invalid or duplicate custom transport")
      custom.push(name)
      continue
    }
    if ((exported !== "Http" && exported !== "Mcp") || node.expression.name.text !== "transport") throw new Error("unsupported native transport provider")
    const transport = exported.toLowerCase() as "http" | "mcp"
    if (arrays.has(transport) || node.arguments.length !== 1 || !ts.isArrayLiteralExpression(node.arguments[0]!)) throw new Error("unsupported native transport declaration")
    const array = node.arguments[0]!; arrays.set(transport, array); parseEntries(array.elements, transport)
  }
  return { file, source, arrays, registrations, custom }
}
