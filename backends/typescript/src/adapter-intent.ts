import * as path from "node:path"
import * as fs from "node:fs"
import ts from "typescript"

function adapterIntent(root: string, feature: string, name: string, registration?: string, constructor?: string) {
  const slug = /^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$/
  if (!slug.test(feature) || !slug.test(name)) throw new Error("Invalid adapter identity")
  const module = path.join(root, "src/modules", feature)
  const file = path.join(module, "adapters/outbound", name + ".ts")
  const source = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true)
  const symbol = name.split("-").map(part => part[0]!.toUpperCase() + part.slice(1)).join("")
  const imports = new Map<string, { path: string; exported: string }>()
  const localTypes = new Map<string, ts.TypeNode>()
  let adapter: ts.VariableDeclaration | undefined
  for (const statement of source.statements) {
    if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier)) {
      const bindings = statement.importClause?.namedBindings
      if (bindings && ts.isNamedImports(bindings)) for (const item of bindings.elements)
        imports.set(item.name.text, { path: statement.moduleSpecifier.text, exported: item.propertyName?.text ?? item.name.text })
      else if (bindings) imports.set(bindings.name.text, { path: statement.moduleSpecifier.text, exported: "*" })
    }
    if (ts.isTypeAliasDeclaration(statement)) localTypes.set(statement.name.text, statement.type)
    if (ts.isVariableStatement(statement) && statement.modifiers?.some(modifier => modifier.kind === ts.SyntaxKind.ExportKeyword)) {
      for (const item of statement.declarationList.declarations)
        if (ts.isIdentifier(item.name) && item.name.text === symbol) adapter = item
    }
  }
  if (!adapter?.initializer) throw new Error("Native adapter export is missing")
  const ports = new Set<string>()
  const seen = new Set<ts.Node>()
  const search = (node: ts.Node) => {
    if (seen.has(node)) return
    seen.add(node)
    if (ts.isTypeReferenceNode(node) && ts.isIdentifier(node.typeName)) {
      const local = localTypes.get(node.typeName.text)
      if (local) search(local)
    }
    if (ts.isTypeReferenceNode(node) && ts.isQualifiedName(node.typeName) && node.typeName.right.text === "Shape") {
      const service = node.typeName.left
      const imported = ts.isIdentifier(service)
        ? imports.get(service.text)
        : ts.isIdentifier(service.left) && service.right.text === "Service" ? imports.get(service.left.text) : undefined
      const expected = ts.isIdentifier(service) ? "Service" : "*"
      const query = node.typeArguments?.[0]
      if (imported?.path === "effect/Context" && imported.exported === expected &&
        query && ts.isTypeQueryNode(query) && ts.isIdentifier(query.exprName)) {
        const binding = imports.get(query.exprName.text)
        if (binding?.path.startsWith(".")) {
          const declaration = path.resolve(path.dirname(file), binding.path)
          const relative = path.relative(path.join(module, "ports/outbound"), declaration)
          if (!relative.startsWith(".." + path.sep) && !path.isAbsolute(relative) && relative !== "..")
            ports.add(`port:${feature}/outbound/${binding.exported}`)
        }
      }
    }
    ts.forEachChild(node, search)
  }
  if (adapter.type) search(adapter.type)
  // Use type assertions on the exported expression, not unrelated casts in its body.
  let initializer = adapter.initializer
  while (ts.isParenthesizedExpression(initializer) || ts.isSatisfiesExpression(initializer) || ts.isAsExpression(initializer)) {
    if (ts.isSatisfiesExpression(initializer) || ts.isAsExpression(initializer)) search(initializer.type)
    initializer = initializer.expression
  }
  let postgres = false
  const evidence = (node: ts.Node) => {
    if (ts.isCallExpression(node)) {
      if (ts.isIdentifier(node.expression)) {
        const binding = imports.get(node.expression.text)
        if (binding?.path === "@groot/typescript-storage" && binding.exported === "connectPostgres") postgres = true
      } else if (ts.isPropertyAccessExpression(node.expression) && ts.isIdentifier(node.expression.expression)) {
        const binding = imports.get(node.expression.expression.text)
        if (binding?.path === "@groot/typescript-storage" && binding.exported === "*" && node.expression.name.text === "connectPostgres") postgres = true
      }
    }
    ts.forEachChild(node, evidence)
  }
  evidence(initializer)
  // A binding can be the only annotation on an inferred Effect. Check the
  // actual import at the provider site before using its compiler-checked ports.
  let bound = false
  if (registration && constructor) {
    const site = path.resolve(root, registration)
    if (!site.startsWith(module + path.sep) || !site.endsWith(".ts")) throw new Error("Invalid adapter registration site")
    const declaration = ts.createSourceFile(site, fs.readFileSync(site, "utf8"), ts.ScriptTarget.Latest, true)
    bound = declaration.statements.some(statement => {
      if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier) || statement.importClause?.isTypeOnly) return false
      const bindings = statement.importClause?.namedBindings
      const target = path.resolve(path.dirname(site), statement.moduleSpecifier.text)
      if (target !== file && target !== file.slice(0, -3) && target !== file.slice(0, -3) + ".js") return false
      return !!bindings && ts.isNamedImports(bindings) && bindings.elements.some(item =>
        !item.isTypeOnly && item.name.text === constructor && (item.propertyName?.text ?? item.name.text) === symbol)
    })
  }
  return { ports: [...ports].sort(), postgres, bound }
}

try {
  const [root, feature, name, registration, constructor] = process.argv.slice(2)
  if (!root || !feature || !name) throw new Error("Expected project, feature and adapter name")
  console.log(JSON.stringify(adapterIntent(path.resolve(root), feature, name, registration, constructor)))
} catch (error) {
  console.error(error instanceof Error ? error.message : "Could not determine native adapter intent")
  process.exitCode = 1
}
