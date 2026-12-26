import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"

export type CatalogEntry = {
  tag: string
  code: string
  category: "invalid" | "unavailable"
  status: 400 | 503
  message: string
}

export type LocatedFault = {
  definition: CatalogEntry
  source: { file: string; line: number; column: number }
}

const publicCode = /^[a-z][a-z0-9_-]*(?:\.[a-z][a-z0-9_-]*)+$/
const featureName = /^[a-z][a-z0-9-]*$/
const tagName = /^[A-Z][A-Za-z0-9_]*$/
const controls = /[\x00-\x1f\x7f]/

export function unwrapLiteral(value: ts.Expression): ts.Expression {
  while (ts.isParenthesizedExpression(value) || ts.isAsExpression(value) || ts.isSatisfiesExpression(value))
    value = value.expression
  return value
}

export function readFaultCatalog(root: string, feature: string): LocatedFault[] {
  if (!featureName.test(feature)) throw new Error("invalid fault catalog module")
  const relative = `src/modules/${feature}/errors.ts`
  const target = path.join(root, relative)
  if (!fs.existsSync(target)) return []
  if (fs.realpathSync(target) !== path.join(fs.realpathSync(root), relative)) throw new Error("fault catalog path must be project-owned")
  const source = ts.createSourceFile(target, fs.readFileSync(target, "utf8"), ts.ScriptTarget.Latest, true)
  const fail = (node: ts.Node, message: string): never => {
    const location = source.getLineAndCharacterOfPosition(node.getStart(source))
    throw new Error(`GRT501 ${relative}:${location.line + 1}:${location.character + 1}: ${message}`)
  }
  const imports = runtimeImports(source, "Fault")
  const definitions = source.statements.filter(ts.isVariableStatement)
    .filter(statement => statement.modifiers?.some(modifier => modifier.kind === ts.SyntaxKind.ExportKeyword))
    .flatMap(statement => [...statement.declarationList.declarations])
    .filter(declaration => ts.isIdentifier(declaration.name) && declaration.name.text === "Errors")
  const value = definitions.length === 1 && definitions[0]!.initializer ? unwrapLiteral(definitions[0]!.initializer!) : undefined
  if (!value || !ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression) ||
      !ts.isIdentifier(value.expression.expression) || !imports.has(value.expression.expression.text) ||
      value.expression.name.text !== "catalog" || value.arguments.length !== 1)
    return fail(source, "declare one exported Errors catalog with Fault.catalog")
  const entries = unwrapLiteral(value.arguments[0]!)
  if (!ts.isArrayLiteralExpression(entries)) return fail(entries, "fault catalog must be a literal list")
  const codes = new Set<string>()
  const tags = new Set<string>()
  return entries.elements.map(entry => {
    const item = unwrapLiteral(entry)
    if (!ts.isObjectLiteralExpression(item)) return fail(item, "fault catalog entry must be a static object")
    const fields = new Map<string, string | number>()
    for (const property of item.properties) {
      if (!ts.isPropertyAssignment(property) || !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)))
        return fail(property, "fault catalog fields must be explicit literals")
      const name = property.name.text
      const literal = unwrapLiteral(property.initializer)
      if (fields.has(name) || (name === "status" ? !ts.isNumericLiteral(literal) : !ts.isStringLiteral(literal)))
        return fail(property, "fault catalog fields must be unique literals")
      fields.set(name, name === "status" ? Number(literal.getText(source)) : (literal as ts.StringLiteral).text)
    }
    const { tag, code, category, status, message } = Object.fromEntries(fields)
    if (fields.size !== 5 || typeof tag !== "string" || !tagName.test(tag) ||
        typeof code !== "string" || code.length > 80 || !publicCode.test(code) || !code.startsWith(feature + ".") ||
        (category !== "invalid" && category !== "unavailable") ||
        status !== (category === "invalid" ? 400 : 503) ||
        typeof message !== "string" || !message.trim() || message.length > 512 || controls.test(message))
      return fail(item, "fault catalog entry requires a module-owned code, tag, supported category/status and safe public message")
    if (codes.has(code) || tags.has(tag)) return fail(item, "duplicate fault catalog code or tag")
    codes.add(code)
    tags.add(tag)
    const position = source.getLineAndCharacterOfPosition(item.getStart(source))
    return { definition: { tag, code, category, status: status as 400 | 503, message },
      source: { file: relative, line: position.line + 1, column: position.character + 1 } }
  })
}

export function runtimeImports(source: ts.SourceFile, name: string): Set<string> {
  const bindings = new Set<string>()
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier) ||
        statement.moduleSpecifier.text !== "@groot/typescript-runtime") continue
    const named = statement.importClause?.namedBindings
    if (named && ts.isNamedImports(named))
      for (const entry of named.elements)
        if ((entry.propertyName ?? entry.name).text === name) bindings.add(entry.name.text)
  }
  return bindings
}

/** Exported native tagged failures require a public catalog binding. */
export function checkUncatalogedTaggedFailures(
  root: string,
  program: ts.Program,
  catalog: ReadonlyMap<string, ReadonlySet<string>>,
): void {
  const checker = program.getTypeChecker()
  const sources = [...program.getSourceFiles()].sort((a, b) => a.fileName < b.fileName ? -1 : 1)
  for (const source of sources) {
    const file = path.relative(root, source.fileName).split(path.sep).join("/")
    const feature = /^src\/modules\/([a-z0-9-]+)\/(?:app|domain|errors)\//.exec(file)?.[1]
    if (!feature || source.isDeclarationFile || /(?:^|[/.])(test|spec)\.[cm]?tsx?$/.test(file)) continue
    for (const node of source.statements) {
      if (!ts.isClassDeclaration(node) || !node.modifiers?.some(modifier => modifier.kind === ts.SyntaxKind.ExportKeyword)) continue
      for (const base of node.heritageClauses?.flatMap(clause => [...clause.types]) ?? []) {
        let factory = base.expression
        while (ts.isCallExpression(factory)) factory = factory.expression
        let symbol = checker.getSymbolAtLocation(ts.isPropertyAccessExpression(factory) ? factory.name : factory)
        if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol)
        if (symbol?.name !== "TaggedError" || !symbol.declarations?.some(declaration =>
          /\/effect\/.*\/Schema\.d\.[cm]?ts$/.test(declaration.getSourceFile().fileName.split(path.sep).join("/")))) continue
        const tag = checker.getTypeAtLocation(node).getProperty("_tag")
        const tagType = tag && checker.getTypeOfSymbolAtLocation(tag,node)
        if (tagType?.isStringLiteral() && catalog.get(feature)?.has(tagType.value)) continue
        const position = source.getLineAndCharacterOfPosition(node.getStart(source))
        throw new Error(`GRT502 ${file}:${position.line + 1}:${position.character + 1}: Bind this exported tagged error in its module fault catalog`)
      }
    }
  }
}
