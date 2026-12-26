import * as fs from "node:fs"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import ts from "typescript"

type Diagnostic = {
  rule: string
  file: string
  line: number
  column: number
  chain: string[]
  message: string
  remediation: string
}
type Edge = { spec: string; target?: string; node: ts.Node; symbols: string[] }
const byPath = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0)
export function check(root: string): Diagnostic[] {
  root = path.resolve(root)
  const configFile = path.join(root, "tsconfig.json")
  if (!fs.existsSync(configFile)) throw new Error("missing tsconfig.json")
  const read = ts.readConfigFile(configFile, ts.sys.readFile)
  if (read.error) throw new Error("invalid tsconfig.json")
  const parsed = ts.parseJsonConfigFileContent(read.config, ts.sys, root)
  if (parsed.errors.length) throw new Error("invalid tsconfig.json")
  const program = ts.createProgram(parsed.fileNames, {
    ...parsed.options,
    noEmit: true,
  })
  const sourceFiles = program
    .getSourceFiles()
    .filter(
      (s) =>
        !s.isDeclarationFile &&
        s.fileName.startsWith(root + path.sep) &&
        !s.fileName.includes(`${path.sep}node_modules${path.sep}`) &&
        !/(?:^|[/.])(test|spec)\.[cm]?tsx?$/.test(s.fileName),
    )
  const files = new Map(sourceFiles.map((s) => [path.resolve(s.fileName), s]))
  const graph = new Map<string, Edge[]>()
  const relative = (file: string) =>
    path.relative(root, file).split(path.sep).join("/")
  for (const source of sourceFiles) {
    const edges: Edge[] = []
    for (const stmt of source.statements) {
      if (
        (!ts.isImportDeclaration(stmt) && !ts.isExportDeclaration(stmt)) ||
        !stmt.moduleSpecifier ||
        !ts.isStringLiteral(stmt.moduleSpecifier)
      )
        continue
      const spec = stmt.moduleSpecifier.text
      const resolved = ts.resolveModuleName(
        spec,
        source.fileName,
        parsed.options,
        ts.sys,
      ).resolvedModule?.resolvedFileName
      const symbols: string[] = []
      if (ts.isImportDeclaration(stmt)) {
        const bindings = stmt.importClause?.namedBindings
        if (bindings && ts.isNamedImports(bindings))
          for (const element of bindings.elements)
            symbols.push((element.propertyName ?? element.name).text)
        else if (bindings && ts.isNamespaceImport(bindings)) symbols.push("*")
        if (stmt.importClause?.name) symbols.push("default")
      }
      edges.push({
        spec,
        ...(resolved && files.has(path.resolve(resolved))
          ? { target: path.resolve(resolved) }
          : {}),
        node: stmt,
        symbols,
      })
    }
    function dynamicImports(node: ts.Node): void {
      if (
        ts.isCallExpression(node) &&
        node.expression.kind === ts.SyntaxKind.ImportKeyword &&
        node.arguments[0] &&
        ts.isStringLiteral(node.arguments[0])
      ) {
        const spec = node.arguments[0].text
        const resolved = ts.resolveModuleName(
          spec,
          source.fileName,
          parsed.options,
          ts.sys,
        ).resolvedModule?.resolvedFileName
        edges.push({
          spec,
          ...(resolved && files.has(path.resolve(resolved))
            ? { target: path.resolve(resolved) }
            : {}),
          node,
          symbols: ["*"],
        })
      }
      ts.forEachChild(node, dynamicImports)
    }
    dynamicImports(source)
    graph.set(path.resolve(source.fileName), edges)
  }
  const issues: Diagnostic[] = []
  function issue(
    rule: string,
    source: ts.SourceFile,
    node: ts.Node,
    chain: string[],
    message: string,
    remediation: string,
  ) {
    const pos = source.getLineAndCharacterOfPosition(node.getStart(source))
    issues.push({
      rule,
      file: relative(source.fileName),
      line: pos.line + 1,
      column: pos.character + 1,
      chain,
      message,
      remediation,
    })
  }
  const feature = (file: string) =>
    /^src\/modules\/([^/]+)\//.exec(relative(file))?.[1]
  const layer = (file: string) =>
    /^src\/modules\/[^/]+\/(domain|app|ports\/(?:inbound|outbound)|adapters\/(?:inbound|outbound))(?:\/|\.)/.exec(
      relative(file),
    )?.[1]
  function forbidden(from: string, to: string, spec: string): boolean {
    if (from === "domain")
      return (
        to !== "domain" ||
        /^(?:effect(?:\/|$)|@groot\/|node:|@effect\/|@opentelemetry\/|pg(?:\/|$)|mcp)/.test(
          spec,
        )
      )
    if (from === "ports/inbound" || from === "ports/outbound")
      return to !== "domain" && to !== from
    if (from === "adapters/inbound")
      return (
        to === "app" || to === "ports/outbound" || to === "adapters/outbound"
      )
    if (from === "app")
      return to === "adapters/inbound" || to === "adapters/outbound"
    if (from === "adapters/outbound")
      return to === "app" || to === "ports/inbound" || to === "adapters/inbound"
    return false
  }
  const moduleExports = new Map<string, Set<string>>(),
    moduleImports = new Map<string, Set<string>>(),
    moduleSources = new Map<string, ts.SourceFile>()
  for (const source of sourceFiles) {
    if (path.basename(source.fileName) !== "module.ts") continue
    const owner = feature(source.fileName)
    if (!owner) continue
    const importedModules = new Map<string, string>()
    for (const edge of graph.get(path.resolve(source.fileName)) ?? []) {
      const target = edge.target && feature(edge.target)
      if (!target || path.basename(edge.target!) !== "module.ts") continue
      if (ts.isImportDeclaration(edge.node)) {
        const bindings = edge.node.importClause?.namedBindings
        if (bindings && ts.isNamedImports(bindings))
          for (const element of bindings.elements)
            importedModules.set(element.name.text, target)
      }
    }
    const exports = new Set<string>(),
      imports = new Set<string>()
    function visitModule(node: ts.Node): void {
      if (
        ts.isCallExpression(node) &&
        ts.isPropertyAccessExpression(node.expression) &&
        node.expression.name.text === "module" &&
        node.arguments[0] &&
        ts.isObjectLiteralExpression(node.arguments[0])
      ) {
        for (const prop of node.arguments[0].properties)
          if (
            ts.isPropertyAssignment(prop) &&
            ts.isIdentifier(prop.name) &&
            ts.isArrayLiteralExpression(prop.initializer)
          ) {
            if (prop.name.text === "exports")
              for (const entry of prop.initializer.elements) {
                if (ts.isIdentifier(entry)) exports.add(entry.text)
                else if (ts.isStringLiteral(entry)) exports.add(entry.text)
              }
            if (prop.name.text === "imports")
              for (const entry of prop.initializer.elements) {
                if (ts.isIdentifier(entry) && importedModules.has(entry.text))
                  imports.add(importedModules.get(entry.text)!)
                else if (ts.isStringLiteral(entry)) imports.add(entry.text)
              }
          }
      }
      ts.forEachChild(node, visitModule)
    }
    visitModule(source)
    moduleExports.set(owner, exports)
    moduleImports.set(owner, imports)
    moduleSources.set(owner, source)
  }
  const visited = new Set<string>(),
    active: string[] = []
  function visitDependencies(name: string): void {
    if (active.includes(name)) {
      const source = moduleSources.get(name)!
      const chain = [...active.slice(active.indexOf(name)), name]
      issue(
        "GRT104",
        source,
        source,
        chain,
        "Cyclic module imports",
        "Remove the cycle by moving a shared contract to an independent module.",
      )
      return
    }
    if (visited.has(name)) return
    active.push(name)
    for (const target of moduleImports.get(name) ?? [])
      if (moduleSources.has(target)) visitDependencies(target)
    active.pop()
    visited.add(name)
  }
  for (const name of [...moduleSources.keys()].sort(byPath))
    visitDependencies(name)
  for (const source of sourceFiles) {
    const file = path.resolve(source.fileName),
      startLayer = layer(file),
      startFeature = feature(file)
    if (!startLayer || !startFeature) continue
    const queue: { file: string; chain: string[]; first?: Edge }[] = [
      { file, chain: [relative(file)] },
    ]
    const seen = new Set<string>([file])
    while (queue.length) {
      const current = queue.shift()!
      for (const edge of graph.get(current.file) ?? []) {
        const nextLayer = edge.target ? layer(edge.target) : undefined
        const nextFeature = edge.target ? feature(edge.target) : undefined
        const chain = [
          ...current.chain,
          edge.target ? relative(edge.target) : edge.spec,
        ]
        if (edge.target && nextFeature && nextFeature !== startFeature) {
          const allowed =
            nextLayer === "ports/inbound" &&
            edge.symbols.length > 0 &&
            edge.symbols.every((symbol) =>
              moduleExports.get(nextFeature)?.has(symbol),
            ) &&
            moduleImports.get(startFeature)?.has(nextFeature)
          if (!allowed)
            issue(
              "GRT102",
              source,
              current.first?.node ?? edge.node,
              chain,
              "Cross-module dependency is not explicitly exported and imported",
              "Export the inbound port and declare the module import, or remove the dependency.",
            )
        }
        const external = edge.spec.replace(/^node:/, "")
        const ioDependency =
          /^(?:fs(?:\/|$)|http(?:\/|$)|https(?:\/|$)|net(?:\/|$)|tls(?:\/|$)|dgram(?:\/|$)|child_process(?:\/|$)|worker_threads(?:\/|$)|dns(?:\/|$)|pg(?:\/|$)|@effect\/platform|@opentelemetry\/|@modelcontextprotocol\/|@groot\/)/.test(
            external,
          )
        const badExternal =
          !edge.target &&
          (startLayer === "domain"
            ? ioDependency || /^(?:effect(?:\/|$)|@effect\/)/.test(external)
            : ["app", "ports/inbound", "ports/outbound"].includes(startLayer) &&
              ioDependency)
        if (
          badExternal ||
          (nextLayer &&
            nextFeature === startFeature &&
            forbidden(startLayer, nextLayer, edge.spec))
        ) {
          issue(
            "GRT101",
            source,
            current.first?.node ?? edge.node,
            chain,
            `Forbidden dependency from ${startLayer}`,
            "Move this dependency to an appropriate adapter or port.",
          )
          continue
        }
        if (edge.target && !seen.has(edge.target)) {
          seen.add(edge.target)
          queue.push({ file: edge.target, chain, first: current.first ?? edge })
        }
      }
    }
    const effectNamespaces = new Set<string>(),
      effectExecutors = new Map<string, string>()
    for (const stmt of source.statements) {
      if (
        !ts.isImportDeclaration(stmt) ||
        !ts.isStringLiteral(stmt.moduleSpecifier)
      )
        continue
      const bindings = stmt.importClause?.namedBindings
      if (
        stmt.moduleSpecifier.text === "effect/Effect" &&
        bindings &&
        ts.isNamespaceImport(bindings)
      )
        effectNamespaces.add(bindings.name.text)
      if (bindings && ts.isNamedImports(bindings))
        for (const item of bindings.elements) {
          const original = (item.propertyName ?? item.name).text
          if (stmt.moduleSpecifier.text === "effect" && original === "Effect")
            effectNamespaces.add(item.name.text)
          if (
            stmt.moduleSpecifier.text === "effect/Effect" &&
            /^(runPromise|runSync|runFork|runCallback|runPromiseExit|runSyncExit)$/.test(
              original,
            )
          )
            effectExecutors.set(item.name.text, original)
        }
    }
    function visit(node: ts.Node) {
      if (
        ts.isCallExpression(node) &&
        node.expression.kind === ts.SyntaxKind.ImportKeyword &&
        (!node.arguments[0] || !ts.isStringLiteral(node.arguments[0]))
      )
        issue(
          "GRT105",
          source,
          node,
          [relative(file), "dynamic import"],
          "Dynamic import cannot be statically checked",
          "Use a static import with a literal module path.",
        )
      if (
        startLayer === "app" &&
        (((ts.isFunctionDeclaration(node) ||
          ts.isFunctionExpression(node) ||
          ts.isArrowFunction(node) ||
          ts.isMethodDeclaration(node)) &&
          node.modifiers?.some((m) => m.kind === ts.SyntaxKind.AsyncKeyword)) ||
          (ts.isNewExpression(node) &&
            ts.isIdentifier(node.expression) &&
            node.expression.text === "Promise") ||
          (ts.isCallExpression(node) &&
            ts.isIdentifier(node.expression) &&
            node.expression.text === "fetch"))
      )
        issue(
          "GRT103",
          source,
          node,
          [relative(file), "unmanaged async"],
          "Unmanaged async execution in application code",
          "Represent asynchronous work as an Effect or move I/O to an adapter.",
        )
      if (ts.isCallExpression(node)) {
        let call: string | undefined
        if (ts.isIdentifier(node.expression))
          call = effectExecutors.get(node.expression.text)
        if (
          ts.isPropertyAccessExpression(node.expression) &&
          ts.isIdentifier(node.expression.expression) &&
          effectNamespaces.has(node.expression.expression.text) &&
          /^(runPromise|runSync|runFork|runCallback|runPromiseExit|runSyncExit)$/.test(
            node.expression.name.text,
          )
        )
          call = node.expression.name.text
        if (call)
          issue(
            "GRT103",
            source,
            node,
            [relative(file), `Effect.${call}`],
            "Effect execution is unmanaged inside application code",
            "Return the Effect to the application boundary instead of running it here.",
          )
      }
      ts.forEachChild(node, visit)
    }
    visit(source)
  }
  issues.sort(
    (a, b) =>
      byPath(a.file, b.file) ||
      a.line - b.line ||
      a.column - b.column ||
      byPath(a.rule, b.rule) ||
      byPath(a.chain.join("/"), b.chain.join("/")),
  )
  return issues
}
if (
  process.argv[1] &&
  fs.realpathSync(process.argv[1]) ===
    fs.realpathSync(fileURLToPath(import.meta.url))
) {
  try {
    if (!process.argv[2]) throw new Error("usage: check-cli.ts <project-dir>")
    const diagnostics = check(process.argv[2])
    process.stdout.write(JSON.stringify(diagnostics) + "\n")
    if (diagnostics.length) process.exitCode = 1
  } catch (error) {
    console.error(error instanceof Error ? error.message : error)
    process.exitCode = 2
  }
}
