import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"
import { unwrapLiteral } from "./fault-catalog.ts"

// Contract export records policy presence from owned application source. It
// never loads the policy module or invokes a verification callback.
export function readProtectedAccess(root: string): boolean {
  return readAccessKind(root) !== "none"
}

/** True only for statically verified Groot Heimdall factory declarations. */
export function readHeimdallAccess(root: string): boolean {
  return readAccessKind(root) === "heimdall"
}

function readAccessKind(root: string): "none" | "other" | "heimdall" {
  const file = path.join(root, "src/bootstrap/application.ts")
  if (!fs.existsSync(file)) return "none"
  const program = ts.createProgram([file], { target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.NodeNext, noEmit: true })
  const source = program.getSourceFile(file)
  if (!source) throw new Error("application source cannot be read")
  const checker = program.getTypeChecker()
  const runtimeImport = (identifier: ts.Identifier, expected: string): boolean => {
    const symbol = checker.getSymbolAtLocation(identifier)
    return symbol?.declarations?.some(declaration => {
      if (!ts.isImportSpecifier(declaration)) return false
      const imported = declaration.propertyName?.text ?? declaration.name.text
      const statement = declaration.parent.parent.parent
      return imported === expected && ts.isImportDeclaration(statement) &&
        !declaration.isTypeOnly && !statement.importClause?.isTypeOnly &&
        ts.isStringLiteral(statement.moduleSpecifier) && statement.moduleSpecifier.text === "@groot/typescript-runtime"
    }) === true
  }
  const declarations = source.statements.filter(ts.isVariableStatement)
    .filter(statement => statement.modifiers?.some(modifier => modifier.kind === ts.SyntaxKind.ExportKeyword))
    .flatMap(statement => [...statement.declarationList.declarations])
  const applications = declarations.filter(declaration => ts.isIdentifier(declaration.name) && declaration.name.text === "Application")
  const application = applications.length === 1 && (applications[0]!.parent.flags & ts.NodeFlags.Const) !== 0 ? applications[0] : undefined
  const value = application?.initializer && unwrapLiteral(application.initializer)
  if (!value || !ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression) ||
      !ts.isIdentifier(value.expression.expression) || !runtimeImport(value.expression.expression, "Groot") ||
      value.expression.name.text !== "application" || !value.arguments[0])
    throw new Error("unsupported static application access declaration")
  const definition = unwrapLiteral(value.arguments[0])
  if (!ts.isObjectLiteralExpression(definition)) throw new Error("unsupported static application access declaration")
  if (definition.properties.some(property => ts.isSpreadAssignment(property) ||
    ("name" in property && property.name && ts.isComputedPropertyName(property.name))))
    throw new Error("unsupported static application access declaration")
  const properties = definition.properties.filter(property => "name" in property && property.name &&
    (ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) && property.name.text === "access")
  if (!properties.length) return "none"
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
    const relative = path.relative(fs.realpathSync(root), fs.realpathSync(declaration.getSourceFile().fileName))
    if (relative === ".." || relative.startsWith(".." + path.sep) || path.isAbsolute(relative) ||
        relative.split(path.sep).some(part => ["node_modules", ".groot", "dist"].includes(part))) return value
    seen.add(symbol)
    return resolve(declaration.initializer, seen)
  }
  const policy = resolve(declared)
  if (ts.isObjectLiteralExpression(policy)) return "other"
  if (ts.isCallExpression(policy) && ts.isPropertyAccessExpression(policy.expression) &&
      !policy.questionDotToken && !policy.expression.questionDotToken &&
      ts.isIdentifier(policy.expression.expression) && runtimeImport(policy.expression.expression, "Access") &&
      ["heimdall", "heimdallWithBackend", "heimdallEffect"].includes(policy.expression.name.text) &&
      policy.arguments.length === 2 && policy.arguments.every(argument => !ts.isSpreadElement(argument))) return "heimdall"
  if (ts.isIdentifier(policy) && policy.text === "undefined" && !checker.getSymbolAtLocation(policy)?.valueDeclaration) return "none"
  throw new Error("application access requires an explicit policy object or constant")
}
