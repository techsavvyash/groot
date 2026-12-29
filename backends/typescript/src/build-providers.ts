import * as fs from "node:fs"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import ts from "typescript"
import { inspectConfig } from "./config-cli.ts"
import { readFamilies } from "./families.ts"

type Binding = { family: string; file: string; selector: string; choice: string }

const factory = ts.factory

// Remove only private candidate bindings whose last reference disappeared.
// Keep shared imports, exports, side-effect imports and unrelated declarations.
function trimProviders(source: ts.SourceFile, excluded: Set<string>): ts.SourceFile {
  if (!excluded.size) return source
  const locals = new Map<string, ts.VariableDeclaration>()
  const references = new Map<string, number>()
  for (const statement of source.statements) {
    if (!ts.isVariableStatement(statement) || !(statement.declarationList.flags & ts.NodeFlags.Const) ||
        statement.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword)) continue
    for (const decl of statement.declarationList.declarations) {
      if (ts.isIdentifier(decl.name) && decl.initializer) locals.set(decl.name.text, decl)
    }
  }
  function count(node: ts.Node, delta: number) {
    if (ts.isImportDeclaration(node)) return
    if (ts.isIdentifier(node) && locals.get(node.text)?.name !== node) {
      references.set(node.text, (references.get(node.text) ?? 0) + delta)
    }
    ts.forEachChild(node, child => count(child, delta))
  }
  count(source, 1)
  const removed = new Set<ts.VariableDeclaration>()
  // Follow simple aliases such as const Primary = Postgres. Other constants
  // and exports belong to the application, even if they appear unused here.
  function release(name: string) {
    if (references.get(name)) return
    const decl = locals.get(name)
    if (!decl?.initializer || removed.has(decl)) return
    removed.add(decl)
    count(decl, -1)
    let expr = decl.initializer
    while (ts.isParenthesizedExpression(expr) || ts.isAsExpression(expr) || ts.isSatisfiesExpression(expr))
      expr = expr.expression
    if (ts.isIdentifier(expr)) {
      excluded.add(expr.text)
      release(expr.text)
    }
  }
  for (const name of excluded) release(name)
  const statements: ts.Statement[] = []
  for (const statement of source.statements) {
    if (ts.isVariableStatement(statement) && removed.size) {
      const list = statement.declarationList
      const keep = list.declarations.filter(d => !removed.has(d))
      if (keep.length) statements.push(factory.updateVariableStatement(statement, statement.modifiers,
        factory.updateVariableDeclarationList(list, keep)))
      continue
    }
    const clause = ts.isImportDeclaration(statement) && statement.importClause
    const named = clause && clause.namedBindings
    if (!ts.isImportDeclaration(statement) || !clause || !named || !ts.isNamedImports(named)) {
      statements.push(statement)
      continue
    }
    const remaining = named.elements.filter(e => !excluded.has(e.name.text) || references.get(e.name.text))
    if (remaining.length === named.elements.length) {
      statements.push(statement)
    } else if (remaining.length || clause.name) {
      const bindings = remaining.length ? factory.updateNamedImports(named, remaining) : undefined
      const next = factory.updateImportClause(clause, clause.isTypeOnly, clause.name, bindings)
      statements.push(factory.updateImportDeclaration(statement, statement.modifiers, next, statement.moduleSpecifier, statement.attributes))
    }
  }
  return factory.updateSourceFile(source, statements)
}

/** Narrow only a private build stage. Keep the original application and IR intact. */
export function specializeProviders(root: string, bindings: readonly Binding[]) {
  const pins = new Map(bindings.map(b => [b.family, b]))
  const choices = new Map(bindings.map(b => [b.selector, b.choice]))
  const files = new Set<string>()
  const modules = new Set<string>()
  for (const { file, family } of bindings) {
    const module = family.slice("family:".length).split("/")[0]!
    if (!/^[a-z][a-z0-9-]*$/.test(module) ||
        ![`src/modules/${module}/module.ts`, `src/modules/${module}/services.ts`].includes(file))
      throw new Error(`Unsupported provider declaration location for ${family}`)
    files.add(path.join(root, file))
    modules.add(module)
  }
  const replacements = new Map<ts.Node, ts.Node>()
  const changed = new Map<ts.SourceFile, Set<string>>()
  const complete = readFamilies(root, [...files], [...modules], site => {
    const pin = pins.get(site.familyId)
    if (!pin) return
    const selected = site.entries.find(e => e.name === pin.choice)
    if (!selected || pin.selector !== site.selectorKey) throw new Error(`Invalid fixed provider for ${site.familyId}`)
    const excluded = changed.get(site.source) ?? new Set<string>()
    for (const e of site.entries) if (e !== selected) excluded.add(e.constructor)
    changed.set(site.source, excluded)
    const call = site.providersCall
    replacements.set(call, factory.updateCallExpression(call, call.expression, call.typeArguments, [selected.argument]))
    pins.delete(site.familyId)
  })
  if (!complete || pins.size || !bindings.length) throw new Error("Could not resolve all TypeScript provider families")

  inspectConfig(root, (definition, call) => {
    const choice = choices.get(definition.key)
    if (!choice || definition.type !== "provider") return
    const [key, options] = call.arguments
    if (!key || !options) throw new Error(`Invalid provider selector ${definition.key}`)
    const value = factory.createStringLiteral(choice)
    const otherOptions = ts.isObjectLiteralExpression(options)
      ? options.properties.filter(p => !(ts.isPropertyAssignment(p) &&
          (ts.isIdentifier(p.name) || ts.isStringLiteral(p.name)) && ["values", "default"].includes(p.name.text)))
      : [factory.createSpreadAssignment(options)]
    const fixed = factory.createObjectLiteralExpression([
      ...otherOptions,
      factory.createPropertyAssignment("values", factory.createArrayLiteralExpression([value])),
      factory.createPropertyAssignment("default", value),
    ])
    replacements.set(call, factory.updateCallExpression(call, call.expression, call.typeArguments, [key, fixed]))
    changed.set(call.getSourceFile(), new Set())
    choices.delete(definition.key)
  })
  if (choices.size) throw new Error("Could not resolve all TypeScript provider selectors")

  const printer = ts.createPrinter()
  for (const [source, excluded] of changed) {
    const result = ts.transform(source, [context => {
      const visit = (node: ts.Node): ts.Node => replacements.get(node) ?? ts.visitEachChild(node, visit, context)
      return file => ts.visitEachChild(file, visit, context)
    }])
    try {
      fs.writeFileSync(source.fileName, printer.printFile(trimProviders(result.transformed[0]!, excluded)))
    } finally {
      result.dispose()
    }
  }

  // Compile the static import graph, including the generated bootstrap loaded
  // via import(). The project's default include would also emit unused files.
  fs.writeFileSync(path.join(root, "tsconfig.groot-build.json"), JSON.stringify({
    extends: "./tsconfig.json", files: ["src/index.ts"], include: ["src/**/*.d.ts"],
  }))
}

if (process.argv[1] && fs.realpathSync(process.argv[1]) === fs.realpathSync(fileURLToPath(import.meta.url))) {
  try {
    specializeProviders(process.cwd(), JSON.parse(process.argv[2]!))
  } catch (error) {
    console.error(error instanceof Error ? error.message : error)
    process.exitCode = 1
  }
}
