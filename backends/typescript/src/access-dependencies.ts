import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"

const operationID = /^operation:[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*\/[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/
const unsupported = () => new Error("cannot safely determine native access operations; verify declarations and run groot wire")

/** Read generated, checked composition as syntax; never execute project code. */
export function nativeOperationDependencies(root: string): Map<string, Map<"http" | "mcp", Set<string>>> {
  root = fs.realpathSync(root)
  const file = path.join(root, "src/bootstrap/composition.generated.ts")
  if (!fs.existsSync(file) || fs.realpathSync(file) !== file) throw unsupported()
  const source = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true)
  if ((source as ts.SourceFile & { parseDiagnostics?: readonly ts.Diagnostic[] }).parseDiagnostics?.length) throw unsupported()
  const runners = new Set<string>()
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier) ||
        statement.moduleSpecifier.text !== "@groot/typescript-runtime" || statement.importClause?.isTypeOnly ||
        !statement.importClause?.namedBindings || !ts.isNamedImports(statement.importClause.namedBindings)) continue
    for (const binding of statement.importClause.namedBindings.elements) {
      if (!binding.isTypeOnly && (binding.propertyName?.text ?? binding.name.text) === "run") runners.add(binding.name.text)
    }
  }
  const calls = source.statements.filter(ts.isExpressionStatement).map(statement => statement.expression)
    .filter((expression): expression is ts.CallExpression => ts.isCallExpression(expression) && ts.isIdentifier(expression.expression) && runners.has(expression.expression.text))
  if (calls.length !== 1 || !calls[0]!.arguments[0]) throw unsupported()
  const lists: ts.ArrayLiteralExpression[] = []
  const find = (node: ts.Node): void => {
    if (ts.isReturnStatement(node) && node.expression && ts.isObjectLiteralExpression(node.expression)) {
      for (const property of node.expression.properties) {
        if (ts.isPropertyAssignment(property) && ts.isIdentifier(property.name) && property.name.text === "operations" && ts.isArrayLiteralExpression(property.initializer)) lists.push(property.initializer)
      }
    }
    ts.forEachChild(node, find)
  }
  find(calls[0]!.arguments[0]!)
  if (lists.length !== 1) throw unsupported()
  const roots = new Map<string, Map<"http" | "mcp", Set<string>>>()
  for (const element of lists[0]!.elements) {
    if (!ts.isObjectLiteralExpression(element)) throw unsupported()
    const fields = new Map<string, ts.Expression>()
    for (const property of element.properties) {
      if (!ts.isPropertyAssignment(property) || !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) || fields.has(property.name.text)) throw unsupported()
      fields.set(property.name.text, property.initializer)
    }
    const feature = fields.get("feature"), name = fields.get("name")
    if (!feature || !name || !ts.isStringLiteral(feature) || !ts.isStringLiteral(name)) throw unsupported()
    const rootID = `operation:${feature.text}/${name.text}`
    if (!operationID.test(rootID)) throw unsupported()
    const exposed = (transport: "http" | "mcp"): boolean => {
      const expression = fields.get(transport)
      if (expression?.kind === ts.SyntaxKind.TrueKeyword) return true
      if (expression?.kind === ts.SyntaxKind.FalseKeyword) return false
      if (!expression || !ts.isBinaryExpression(expression) || expression.operatorToken.kind !== ts.SyntaxKind.AmpersandAmpersandToken ||
          !ts.isPropertyAccessExpression(expression.right) || !ts.isIdentifier(expression.right.expression) ||
          expression.right.expression.text !== "options" || expression.right.name.text !== transport ||
          (expression.left.kind !== ts.SyntaxKind.TrueKeyword && expression.left.kind !== ts.SyntaxKind.FalseKeyword)) throw unsupported()
      return expression.left.kind === ts.SyntaxKind.TrueKeyword
    }
    const http = exposed("http"), mcp = exposed("mcp")
    if (!http && !mcp) continue
    const required = new Set<string>()
    const dependencies = fields.get("dependencies")
    if (dependencies) {
      if (!ts.isArrayLiteralExpression(dependencies)) throw unsupported()
      for (const dependency of dependencies.elements) {
        if (!ts.isStringLiteral(dependency) || !operationID.test(dependency.text)) throw unsupported()
        required.add(dependency.text)
      }
    }
    const transports = roots.get(rootID) ?? new Map<"http" | "mcp", Set<string>>()
    for (const transport of ["http", "mcp"] as const) {
      if (!(transport === "http" ? http : mcp)) continue
      if (transports.has(transport)) throw unsupported()
      transports.set(transport, required)
    }
    roots.set(rootID, transports)
  }
  return roots
}
