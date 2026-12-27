import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"
import { parseDocument } from "yaml"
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
  root = fs.realpathSync(root)
  const file = path.join(root, "src/bootstrap/application.ts")
  const stat = fs.lstatSync(file, { throwIfNoEntry: false })
  if (!stat) return "none"
  if (!stat.isFile() || fs.realpathSync(file) !== file) throw new Error("application source must be project-owned")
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

/** Public contract inputs use only the reviewed bootstrap artifacts. */
export function readHeimdallContractOptions(root: string): { publicOperations?: string[]; sessionCookieName?: string; mcpResource?: string } {
  root = fs.realpathSync(root)
  if (!readHeimdallAccess(root)) return {}
  const read = (name: string): unknown => {
    const file = path.join(root, "src/bootstrap", name)
    const stat = fs.lstatSync(file, { throwIfNoEntry: false })
    if (!stat) return undefined
    if (!stat.isFile() || fs.realpathSync(file) !== file || stat.size > 1_000_000) throw new Error("invalid Heimdall contract artifact")
    const text = fs.readFileSync(file, "utf8")
    // YAML's duplicate-key check complements JSON.parse's strict syntax check.
    try {
      const parsed = parseDocument(text, { uniqueKeys: true, logLevel: "silent" })
      if (parsed.errors.length || parsed.warnings.length) throw new Error("invalid")
      return JSON.parse(text)
    } catch { throw new Error("invalid Heimdall contract artifact") }
  }
  const object = (value: unknown): value is Record<string, unknown> => !!value && typeof value === "object" && !Array.isArray(value)
  const keys = (value: Record<string, unknown>, allowed: readonly string[]) => Object.keys(value).every(key => allowed.includes(key))
  const permissions = read("heimdall.permissions.json")
  let publicOperations: string[] = []
  if (permissions !== undefined) {
    if (!object(permissions) || Object.entries(permissions).some(([id, value]) => id.length > 160 || !/^operation:[A-Za-z0-9_-]+(?:\/[A-Za-z0-9_.-]+)+$/.test(id) || typeof value !== "string" || value.length > 128 || value !== "@public" && !/^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$/.test(value))) throw new Error("invalid Heimdall permissions artifact")
    publicOperations = Object.entries(permissions).filter(([, value]) => value === "@public").map(([id]) => id)
  }
  const transport = read("heimdall.transport.json")
  if (transport === undefined) return { publicOperations }
  if (!object(transport) || !keys(transport, ["sessionCookie", "mcpResource", "workspaceFromRequest"]) || transport.workspaceFromRequest !== undefined && typeof transport.workspaceFromRequest !== "boolean") throw new Error("invalid Heimdall transport artifact")
  const trusted = (value: unknown, suffix?: string) => {
    if (typeof value !== "string" || value.length > 2048 || /[?#\\\s]/.test(value)) return false
    try { const url = new URL(value); return url.protocol === "https:" && !url.username && !url.password && (suffix === undefined ? value === url.origin || value === url.href : value === url.origin + suffix) } catch { return false }
  }
  const list = (value: unknown, valid: (item: unknown) => boolean) => Array.isArray(value) && value.length > 0 && value.every(valid)
  let sessionCookieName: string | undefined, mcpResource: string | undefined
  if (transport.sessionCookie !== undefined) {
    const cookie = transport.sessionCookie
    if (!object(cookie) || !keys(cookie, ["name", "origins"]) || typeof cookie.name !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(cookie.name) || !list(cookie.origins, item => trusted(item, ""))) throw new Error("invalid Heimdall transport artifact")
    sessionCookieName = cookie.name
  }
  if (transport.mcpResource !== undefined) {
    const resource = transport.mcpResource
    if (!object(resource) || !keys(resource, ["resource", "authorizationServers", "scopesSupported"]) || !trusted(resource.resource, "/mcp") || !list(resource.authorizationServers, item => trusted(item)) || resource.scopesSupported !== undefined && (!Array.isArray(resource.scopesSupported) || !resource.scopesSupported.every(value => typeof value === "string" && /^[\x21\x23-\x5B\x5D-\x7E]{1,128}$/.test(value)))) throw new Error("invalid Heimdall transport artifact")
    mcpResource = resource.resource as string
  }
  return { publicOperations, ...(sessionCookieName ? { sessionCookieName } : {}), ...(mcpResource ? { mcpResource } : {}) }
}
