import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"
import { runtimeImports, unwrapLiteral } from "./fault-catalog.ts"

// Contract export records policy presence from owned application source. It
// never loads the policy module or invokes a verification callback.
export function readProtectedAccess(root: string): boolean {
  const file = path.join(root, "src/bootstrap/application.ts")
  if (!fs.existsSync(file)) return false
  const program = ts.createProgram([file], { target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.NodeNext, noEmit: true })
  const source = program.getSourceFile(file)
  if (!source) throw new Error("application source cannot be read")
  const checker = program.getTypeChecker()
  const runtimes = runtimeImports(source, "Groot")
  const declarations = source.statements.filter(ts.isVariableStatement)
    .filter(statement => statement.modifiers?.some(modifier => modifier.kind === ts.SyntaxKind.ExportKeyword))
    .flatMap(statement => [...statement.declarationList.declarations])
  const application = declarations.find(declaration => ts.isIdentifier(declaration.name) && declaration.name.text === "Application")
  const value = application?.initializer && unwrapLiteral(application.initializer)
  if (!value || !ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression) ||
      !ts.isIdentifier(value.expression.expression) || !runtimes.has(value.expression.expression.text) ||
      value.expression.name.text !== "application" || !value.arguments[0])
    throw new Error("unsupported static application access declaration")
  const definition = unwrapLiteral(value.arguments[0])
  if (!ts.isObjectLiteralExpression(definition)) throw new Error("unsupported static application access declaration")
  const properties = definition.properties.filter(property => "name" in property && property.name &&
    (ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) && property.name.text === "access")
  if (!properties.length) return false
  const property = properties[0]!
  const declared = ts.isPropertyAssignment(property) ? property.initializer :
    ts.isShorthandPropertyAssignment(property) ? property.name : undefined
  if (properties.length !== 1 || !declared) throw new Error("invalid application access declaration")
  const resolve = (value: ts.Expression, seen = new Set<ts.Symbol>()): ts.Expression => {
    value = unwrapLiteral(value)
    if (!ts.isIdentifier(value)) return value
    let symbol = (ts.isShorthandPropertyAssignment(value.parent) ? checker.getShorthandAssignmentValueSymbol(value.parent) :
      checker.getSymbolAtLocation(value))
    if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol)
    const declaration = symbol?.valueDeclaration
    if (!symbol || seen.has(symbol) || !declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer ||
        (declaration.parent.flags & ts.NodeFlags.Const) === 0) return value
    const relative = path.relative(root, declaration.getSourceFile().fileName)
    if (relative.startsWith(".." + path.sep) || path.isAbsolute(relative)) return value
    seen.add(symbol)
    return resolve(declaration.initializer, seen)
  }
  const policy = resolve(declared)
  if (ts.isObjectLiteralExpression(policy)) return true
  if (ts.isIdentifier(policy) && policy.text === "undefined" && !checker.getSymbolAtLocation(policy)?.valueDeclaration) return false
  throw new Error("application access requires an explicit policy object or constant")
}
