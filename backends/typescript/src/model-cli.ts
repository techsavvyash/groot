import { nativeTransports } from "./native-transports.ts"
import { parseBootstrap } from "./application-bootstrap.ts"
import * as fs from "node:fs"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import ts from "typescript"
import { parseDocument } from "yaml"
import { inspect } from "./inspect.ts"
import { nativeTypes, standardWireTypes } from "./model-types.ts"
import { projectTransportSchemas } from "./schema-projection.ts"
import { StaticTransportReader } from "./transport-schema.ts"
import { checkUncatalogedTaggedFailures, readFaultCatalog } from "./fault-catalog.ts"

// The generated bootstrap can remain on disk after a developer replaced or
// removed the entry point. Its presence alone says nothing about live routes.
function loadsComposition(source: ts.SourceFile | undefined): boolean {
  if (!source) return false
  const relative = "./bootstrap/composition.generated.js"
  return source.statements.some(statement => {
    if (ts.isImportDeclaration(statement)) {
      return !statement.importClause && ts.isStringLiteral(statement.moduleSpecifier) &&
        statement.moduleSpecifier.text === relative
    }
    if (!ts.isExpressionStatement(statement) || !ts.isAwaitExpression(statement.expression)) return false
    const call = statement.expression.expression
    if (!ts.isCallExpression(call) || call.expression.kind !== ts.SyntaxKind.ImportKeyword) return false
    const specifier = call.arguments[0]
    return !!specifier && ts.isStringLiteral(specifier) && specifier.text === relative
  })
}

/** Project only source evidence into IR 2 sections. Unsupported analyses stay explicit. */
export function model(root: string, sharedProgram?: ts.Program, reader?: StaticTransportReader) {
  root = fs.realpathSync(root)
  const graph = inspect(root, { allowAmbiguousPorts: true })
  const modules = graph.modules.map((m) => ({
    id: m.id,
    imports: [] as string[],
    exports: [] as string[],
    evidence: "native",
  }))
  const ports: Record<string, unknown>[] = [],
    providers: Record<string, unknown>[] = [],
    families: Record<string, unknown>[] = []
  const seen = new Set<string>()
  function addPort(id: string, moduleId: string) {
    if (seen.has(id)) return
    seen.add(id)
    ports.push({
      id,
      moduleId,
      direction: id.split("/")[1],
      visibility: "private",
      evidence: "native",
    })
  }
  for (const module of graph.modules)
    for (const provider of module.providers) {
      for (const port of provider.ports) addPort(port, module.id)
      providers.push({
        id: provider.id,
        moduleId: module.id,
        constructor: provider.constructor,
        scope: provider.scope,
        portIds: provider.ports,
        source: provider.source,
        kind: "service",
        evidence: "native",
      })
    }
  const files: string[] = []
  const nativeFiles: string[] = []
  const moduleRoot = path.join(root, "src/modules") + path.sep
  function walk(dir: string) {
    for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
      if (e.isFile() && e.name.endsWith(".ts") && (dir + path.sep).startsWith(moduleRoot)) {
        nativeFiles.push(path.join(dir, e.name))
      }
      if (e.isDirectory() && !["node_modules", "dist", ".git"].includes(e.name))
        walk(path.join(dir, e.name))
      else if (e.isFile() && (e.name === "module.ts" || e.name === "services.ts" && fs.existsSync(path.join(dir, "module.ts")) && /["']\.\/services(?:\.js|\.ts)?["']/.test(fs.readFileSync(path.join(dir, "module.ts"), "utf8"))))
        files.push(path.join(dir, e.name))
    }
  }
  walk(root)
  let familyIncomplete = false
  for (const file of files.sort()) {
    const source = ts.createSourceFile(
      file,
      fs.readFileSync(file, "utf8"),
      ts.ScriptTarget.Latest,
      true,
    )
    const moduleName = graph.modules
      .map((m) => m.id.slice(7))
      .find((n) => path.basename(path.dirname(file)) === n)
    if (!moduleName) continue
    const imports = new Map<string, string>()
    let groot = "",
      config = ""
    for (const s of source.statements)
      if (ts.isImportDeclaration(s) && ts.isStringLiteral(s.moduleSpecifier)) {
        const bindings = s.importClause?.namedBindings
        if (bindings && ts.isNamedImports(bindings))
          for (const e of bindings.elements) {
            imports.set(e.name.text, s.moduleSpecifier.text)
            if (
              s.moduleSpecifier.text === "@groot/typescript-runtime" &&
              (e.propertyName?.text ?? e.name.text) === "Groot"
            )
              groot = e.name.text
            if (
              s.moduleSpecifier.text === "@groot/typescript-runtime" &&
              (e.propertyName?.text ?? e.name.text) === "Config"
            )
              config = e.name.text
          }
      }
    function visit(node: ts.Node) {
      if (
        ts.isCallExpression(node) &&
        ts.isPropertyAccessExpression(node.expression) &&
        node.expression.name.text === "select"
      ) {
        const providersCall = node.expression.expression
        if (
          ts.isCallExpression(providersCall) &&
          ts.isPropertyAccessExpression(providersCall.expression) &&
          providersCall.expression.name.text === "providers"
        ) {
          const asCall = providersCall.expression.expression
          if (
            ts.isCallExpression(asCall) &&
            ts.isPropertyAccessExpression(asCall.expression) &&
            asCall.expression.name.text === "as"
          ) {
            const familyCall = asCall.expression.expression
            if (
              ts.isCallExpression(familyCall) &&
              ts.isPropertyAccessExpression(familyCall.expression) &&
              ts.isIdentifier(familyCall.expression.expression) &&
              familyCall.expression.expression.text === groot &&
              familyCall.expression.name.text === "family"
            ) {
              const familyName = familyCall.arguments[0]
              let selector = node.arguments[0]
              if (selector && ts.isIdentifier(selector)) {
                const declaration = source.statements.filter(ts.isVariableStatement).flatMap(s => [...s.declarationList.declarations]).find(d => ts.isIdentifier(d.name) && d.name.text === (selector as ts.Identifier).text)
                selector = declaration?.initializer
              }
              while (selector && (ts.isAsExpression(selector) || ts.isParenthesizedExpression(selector))) selector = selector.expression
              if (
                !familyName ||
                !ts.isStringLiteral(familyName) ||
                !selector ||
                !ts.isCallExpression(selector) ||
                !ts.isPropertyAccessExpression(selector.expression) ||
                !ts.isIdentifier(selector.expression.expression) ||
                selector.expression.expression.text !== config ||
                selector.expression.name.text !== "selector" ||
                !selector.arguments[2] ||
                !ts.isStringLiteral(selector.arguments[2])
              ) {
                familyIncomplete = true
                return
              }
              const familyId = `family:${moduleName}/${familyName.text}`,
                moduleId = `module:${moduleName}`
              const portIds: string[] = []
              for (const port of asCall.arguments) {
                if (!ts.isIdentifier(port)) {
                  familyIncomplete = true
                  return
                }
                const segments = (imports.get(port.text) ?? "").split("/")
                const direction = segments.some(
                  (s) =>
                    s === "inbound" || s === "inbound.ts" || s === "inbound.js",
                )
                  ? "inbound"
                  : segments.some(
                        (s) =>
                          s === "outbound" ||
                          s === "outbound.ts" ||
                          s === "outbound.js",
                      )
                    ? "outbound"
                    : undefined
                if (!direction) {
                  familyIncomplete = true
                  return
                }
                portIds.push(`port:${moduleName}/${direction}/${port.text}`)
              }
              const entries: {
                name: string
                providerId: string
                constructor: string
                source: { file: string; line: number }
              }[] = []
              for (const candidate of providersCall.arguments) {
                if (
                  !ts.isCallExpression(candidate) ||
                  !ts.isPropertyAccessExpression(candidate.expression) ||
                  candidate.expression.name.text !== "named" ||
                  !candidate.arguments[0] ||
                  !ts.isStringLiteral(candidate.arguments[0])
                ) {
                  familyIncomplete = true
                  return
                }
                const provide = candidate.expression.expression
                if (
                  !ts.isCallExpression(provide) ||
                  !ts.isPropertyAccessExpression(provide.expression) ||
                  !ts.isIdentifier(provide.expression.expression) ||
                  provide.expression.expression.text !== groot ||
                  provide.expression.name.text !== "provide" ||
                  !provide.arguments[0] ||
                  !ts.isIdentifier(provide.arguments[0])
                ) {
                  familyIncomplete = true
                  return
                }
                const candidateName = candidate.arguments[0].text
                entries.push({
                  name: candidateName,
                  providerId: `provider:${moduleName}/${familyName.text}/${candidateName}`,
                  constructor: provide.arguments[0].text,
                  source: {
                    file: path.relative(root, file).split(path.sep).join("/"),
                    line:
                      source.getLineAndCharacterOfPosition(provide.getStart())
                        .line + 1,
                  },
                })
              }
              if (
                !portIds.length ||
                !entries.length ||
                new Set(entries.map((e) => e.name)).size !== entries.length ||
                new Set(portIds).size !== portIds.length
              ) {
                familyIncomplete = true
                return
              }
              portIds.sort()
              entries.sort((a, b) =>
                a.name < b.name ? -1 : a.name > b.name ? 1 : 0,
              )
              for (const id of portIds) addPort(id, moduleId)
              for (const e of entries)
                providers.push({
                  id: e.providerId,
                  moduleId,
                  constructor: e.constructor,
                  scope: "application",
                  portIds,
                  kind: "candidate",
                  source: e.source,
                  evidence: "native",
                })
              families.push({
                id: familyId,
                moduleId,
                portIds,
                selectorKey: selector.arguments[2].text,
                candidates: entries.map((e) => ({
                  name: e.name,
                  providerId: e.providerId,
                })),
                source: {
                  file: path.relative(root, file).split(path.sep).join("/"),
                  line:
                    source.getLineAndCharacterOfPosition(familyCall.getStart())
                      .line + 1,
                },
                evidence: "native",
              })
              return
            }
          }
        }
      }
      ts.forEachChild(node, visit)
    }
    visit(source)
  }
  ports.sort((a, b) =>
    String(a.id) < String(b.id) ? -1 : String(a.id) > String(b.id) ? 1 : 0,
  )
  providers.sort((a, b) =>
    String(a.id) < String(b.id) ? -1 : String(a.id) > String(b.id) ? 1 : 0,
  )
  families.sort((a, b) =>
    String(a.id) < String(b.id) ? -1 : String(a.id) > String(b.id) ? 1 : 0,
  )
  const types: Record<string, unknown>[] = []
  const nativeHandlerContracts = new Set<string>()
  const typedHandlerContracts = new Set<string>()
  const operations: Record<string, unknown>[] = [],
    routes: Record<string, unknown>[] = [],
    tools: Record<string, unknown>[] = [],
    requirements: Record<string, unknown>[] = [],
    bindings: Record<string, unknown>[] = []
  const manifest = path.join(root, "groot.yaml")
  let manifestName: string | undefined
  let httpEnabled = true,
    mcpEnabled = true
  if (fs.existsSync(manifest)) {
    const parsed = parseDocument(fs.readFileSync(manifest, "utf8"), {
      logLevel: "silent",
    })
    if (parsed.errors.length || parsed.warnings.length)
      throw new Error("invalid groot.yaml")
    const data = parsed.toJS() as {
      name?: string
      transports?: { http?: { enabled?: boolean }; mcp?: { enabled?: boolean } }
    } | null
    manifestName = data?.name
    httpEnabled = data?.transports?.http?.enabled ?? true
    mcpEnabled = data?.transports?.mcp?.enabled ?? true
    if (typeof httpEnabled !== "boolean" || typeof mcpEnabled !== "boolean")
      throw new Error("invalid transport profile")
  }
  const declarations = nativeTransports(root)
  const application = path.join(root, "src/bootstrap/application.ts")
  let knownModules = false
  if (fs.existsSync(application)) {
    const bootstrap = parseBootstrap(ts.createSourceFile(
      application, fs.readFileSync(application, "utf8"), ts.ScriptTarget.Latest, true,
    ))
    if (manifestName !== undefined && bootstrap.name !== manifestName) {
      throw new Error("native TypeScript application name disagrees with groot.yaml")
    }
    const moduleFiles = files.filter(file => path.basename(file) === "module.ts")
    knownModules = bootstrap.name === manifestName &&
      bootstrap.names.length === graph.modules.length && moduleFiles.length === graph.modules.length &&
      bootstrap.names.every(name => graph.modules.some(m => m.id === `module:${name}`) &&
        moduleFiles.includes(path.join(root, "src/modules", name, "module.ts")))
  }
  const hosts = [
    { id: "host:http", transport: "http", enabled: httpEnabled, evidence: "declared" },
    { id: "host:mcp", transport: "mcp", enabled: mcpEnabled, evidence: "declared" },
  ].filter(host => !declarations || declarations.arrays.has(host.transport))
  for (const transport of declarations?.custom ?? []) {
    hosts.push({ id: "host:" + transport, transport, enabled: true, evidence: "declared" })
  }

  const generatedEntry = path.join(root, "src/bootstrap/composition.generated.ts")
  const entry = fs.existsSync(generatedEntry) ? generatedEntry : path.join(root, "src/index.ts")
  const entryRelative = path.relative(root, entry).split(path.sep).join("/")
  let runnerCount = 0
  let operationLists = 0
  let staticOperations = entry === generatedEntry
  if (fs.existsSync(entry)) {
    const source = ts.createSourceFile(
      entry,
      fs.readFileSync(entry, "utf8"),
      ts.ScriptTarget.Latest,
      true,
    )
    const imported = new Map<string, string>()
    const runNames = new Set<string>()
    for (const statement of source.statements)
      if (
        ts.isImportDeclaration(statement) &&
        statement.importClause?.namedBindings &&
        ts.isNamedImports(statement.importClause.namedBindings)
      )
        for (const e of statement.importClause.namedBindings.elements) {
          imported.set(e.name.text, e.propertyName?.text ?? e.name.text)
          if (
            ts.isStringLiteral(statement.moduleSpecifier) &&
            statement.moduleSpecifier.text === "@groot/typescript-runtime" &&
            (e.propertyName?.text ?? e.name.text) === "run"
          )
            runNames.add(e.name.text)
        }
    function property(
      object: ts.ObjectLiteralExpression,
      name: string,
    ): ts.Expression | undefined {
      const p = object.properties.find(
        (p) =>
          ts.isPropertyAssignment(p) &&
          (ts.isIdentifier(p.name) || ts.isStringLiteral(p.name)) &&
          p.name.text === name,
      )
      return p && ts.isPropertyAssignment(p) ? p.initializer : undefined
    }
    function visit(node: ts.Node) {
      if (
        ts.isPropertyAssignment(node) &&
        (ts.isIdentifier(node.name) || ts.isStringLiteral(node.name)) &&
        node.name.text === "operations" &&
        ts.isArrayLiteralExpression(node.initializer)
      ) {
        operationLists++
        for (const operation of node.initializer.elements) {
          if (!ts.isObjectLiteralExpression(operation)) {
            staticOperations = false
            continue
          }
          const feature = property(operation, "feature"),
            name = property(operation, "name"),
            execute = property(operation, "execute")
          if (
            !feature ||
            !name ||
            !execute ||
            !ts.isStringLiteral(feature) ||
            !ts.isStringLiteral(name) ||
            !graph.modules.some((m) => m.id === `module:${feature.text}`)
          ) {
            staticOperations = false
            continue
          }
          // A private service also has a generated composition entry, but
          // cannot be invoked through either transport. Keep its provider
          // and port evidence without inventing a public operation for it.
          const disabled = (field: string) => {
            const value = property(operation, field)
            return value?.kind === ts.SyntaxKind.FalseKeyword ||
              (!!value && ts.isBinaryExpression(value) &&
                value.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken &&
                value.left.kind === ts.SyntaxKind.FalseKeyword)
          }
          if (disabled("http") && disabled("mcp")) continue
          const mentioned = new Set<string>()
          const scan = (part: ts.Node): void => {
            if (ts.isIdentifier(part) && imported.has(part.text))
              mentioned.add(imported.get(part.text)!)
            ts.forEachChild(part, scan)
          }
          scan(execute)
          const portIds = ports
            .filter(
              (p) =>
                p.moduleId === `module:${feature.text}` &&
                mentioned.has(String(p.id).split("/").at(-1)!),
            )
            .map((p) => String(p.id))
            .sort()

          const operationId = `operation:${feature.text}/${name.text}`
          const existing = operations.find(item => item.id === operationId)
          if (existing) {
            existing.portIds = [...new Set([...(existing.portIds as string[]), ...portIds])].sort()
          } else {
          operations.push({
            id: operationId,
            moduleId: `module:${feature.text}`,
            kind: "operation",
            portIds,
            source: {
              file: entryRelative,
              line:
                source.getLineAndCharacterOfPosition(operation.getStart())
                  .line + 1,
            },
            evidence: "generated",
          })
          }
          const sourceLocation = {
            file: entryRelative,
            line:
              source.getLineAndCharacterOfPosition(operation.getStart()).line +
              1,
            column: source.getLineAndCharacterOfPosition(operation.getStart()).character + 1,
          }
          const isExposed = (field: string) => {
            const value = property(operation, field)
            return (
              value?.kind === ts.SyntaxKind.TrueKeyword ||
              (!!value &&
                ts.isBinaryExpression(value) &&
                value.operatorToken.kind ===
                  ts.SyntaxKind.AmpersandAmpersandToken &&
                value.left.kind === ts.SyntaxKind.TrueKeyword &&
                ts.isPropertyAccessExpression(value.right) &&
                ts.isIdentifier(value.right.expression) &&
                value.right.expression.text === "options" &&
                value.right.name.text === field)
            )
          }
          for (const transport of ["http", "mcp"] as const) {
            if (!isExposed(transport)) {
              if (!disabled(transport)) staticOperations = false
              continue
            }
            const id = `${transport === "http" ? "route" : "tool"}:${feature.text}/${name.text}`
            if (property(operation, "contract") || property(operation, "declaredErrors")) nativeHandlerContracts.add(id)
            if (property(operation, "contract")) typedHandlerContracts.add(id)
            const common = {
              ...standardWireTypes(`module:${feature.text}`,types),
              id,
              moduleId: `module:${feature.text}`,
              operationId: `operation:${feature.text}/${name.text}`,
              hostId: `host:${transport}`,
              source: sourceLocation,
              evidence: "generated",
            }
            if (transport === "http")
              routes.push({
                ...common,
                method: "POST",
                path: {
                  kind: "literal",
                  value: `/v1/${feature.text}/${name.text}`,
                },
              })
            else
              tools.push({
                ...common,
                name: {
                  kind: "literal",
                  value: `${feature.text}_${name.text}`.replaceAll("-", "_"),
                },
              })
            for (const portId of portIds) {
              const requirementId = `requirement:${feature.text}/${name.text}/${transport === "http" ? "route" : "tool"}/${portId.slice(5)}`
              requirements.push({
                id: requirementId,
                consumerId: id,
                portId,
                source: sourceLocation,
                evidence: "generated",
              })
              const targets = [
                ...providers
                  .filter(
                    (p) =>
                      p.kind !== "candidate" &&
                      Array.isArray(p.portIds) &&
                      p.portIds.includes(portId),
                  )
                  .map((p) => String(p.id)),
                ...families
                  .filter(
                    (f) =>
                      Array.isArray(f.portIds) && f.portIds.includes(portId),
                  )
                  .map((f) => String(f.id)),
              ]
              if (targets.length === 1)
                bindings.push({
                  requirementId,
                  targetId: targets[0],
                  source: sourceLocation,
                })
            }
          }
        }
      }
      ts.forEachChild(node, visit)
    }
    function findRun(node: ts.Node): void {
      if (
        ts.isCallExpression(node) &&
        ts.isIdentifier(node.expression) &&
        runNames.has(node.expression.text)
      ) {
        runnerCount++
        if (!ts.isExpressionStatement(node.parent) || node.parent.parent !== source) staticOperations = false
        for (const arg of node.arguments) visit(arg)
      } else ts.forEachChild(node, findRun)
    }
    findRun(source)
  }
  operations.sort((a, b) =>
    String(a.id) < String(b.id) ? -1 : String(a.id) > String(b.id) ? 1 : 0,
  )
  const errors: Record<string, unknown>[] = []
  const catalogTags = new Map<string, Set<string>>()
  for (const module of graph.modules) {
    const feature = module.id.slice(7)
    const catalog = readFaultCatalog(root, feature)
    catalogTags.set(feature, new Set(catalog.map(entry => entry.definition.tag)))
    for (const { definition: entry, source } of catalog) {
      errors.push({
        id: `error:${feature}/${entry.tag}`, moduleId: module.id,
        code: entry.code, category: entry.category, message: entry.message, status: entry.status,
        outcome: entry.category === "invalid" ? "rejected" : "failed",
        source, evidence: "native",
      })
    }
  }
  const diagnostics: Record<string, unknown>[] = []
  if (familyIncomplete) diagnostics.push({ rule: "groot.family.unsupported", severity: "error", message: "Cannot statically resolve provider family" })
  const configFile = path.join(root, "tsconfig.json")
  let checkedSources = false
  let knownPortShapes = false
  let checkedEntry = false
  let checkedProviders = 0
  let projectionProgram: ts.Program | undefined
  if (fs.existsSync(configFile)) {
    const read = ts.readConfigFile(configFile, ts.sys.readFile)
    if (read.error) throw new Error("invalid TypeScript project configuration")
    const parsed = ts.parseJsonConfigFileContent(read.config, ts.sys, root)
    if (parsed.errors.length)
      throw new Error("invalid TypeScript project configuration")
    // Reuse only the same project roots from this invocation. A caller that
    // changes the source set must create a fresh program.
    const roots = parsed.fileNames.map(file => path.resolve(file)).sort()
    const sharedRoots = sharedProgram?.getRootFileNames().map(file => path.resolve(file)).sort()
    const program = sharedProgram && sharedRoots?.length === roots.length &&
      roots.every((file, index) => file === sharedRoots[index]) &&
      JSON.stringify(sharedProgram.getCompilerOptions()) === JSON.stringify({ ...parsed.options, noEmit: true })
      ? sharedProgram
      : ts.createProgram(parsed.fileNames, { ...parsed.options, noEmit: true })
    projectionProgram = program
    checkUncatalogedTaggedFailures(root, program, catalogTags)
    // A removed adapter can still be imported by the previous composition.
    // Syntax checks alone cannot detect dangling imports or invalid bindings.
    checkedSources = knownModules && [application, ...nativeFiles].every(file => !!program.getSourceFile(file)) &&
      program.getSyntacticDiagnostics().length === 0 && program.getSemanticDiagnostics().length === 0
    checkedEntry = checkedSources && !!program.getSourceFile(generatedEntry) &&
      loadsComposition(program.getSourceFile(path.join(root, "src/index.ts")))
    const shapes = nativeTypes(root,program,ports,modules,types)
    knownPortShapes = shapes.ports
    knownModules = checkedSources && shapes.modules
    const checker = program.getTypeChecker()
    for (const module of modules) {
      for (const dependency of module.imports) if (!modules.some(other => other.id === dependency))
        diagnostics.push({ rule: "groot.module.unresolved", severity: "error", message: `Imported module ${dependency} is undeclared`, entityId: module.id })
    }

    for (const provider of providers) {
      const constructor = String(provider.constructor),
        registration = provider.source as { file: string; line: number }
      const sourceFile = program.getSourceFile(path.join(root, registration.file))
      if (!sourceFile) continue
      let identifier: ts.Identifier | undefined
      const find = (node: ts.Node): void => {
        if (!identifier && ts.isIdentifier(node) && node.text === constructor)
          identifier = node
        if (!identifier) ts.forEachChild(node, find)
      }
      find(sourceFile)
      if (!identifier) continue
      let symbol = checker.getSymbolAtLocation(identifier)
      if (symbol && (symbol.flags & ts.SymbolFlags.Alias)) symbol = checker.getAliasedSymbol(symbol)
      const declaration = symbol?.valueDeclaration ?? identifier
      const nativeSource = declaration.getSourceFile()
      const relative = path.relative(root, nativeSource.fileName)
      const useNativeSource = !relative.startsWith(".." + path.sep) && !path.isAbsolute(relative)
      const location = useNativeSource ? declaration : identifier
      const file = location.getSourceFile()
      const position = file.getLineAndCharacterOfPosition(location.getStart(file))
      const source = { file: path.relative(root, file.fileName).split(path.sep).join("/"),
        line: position.line + 1, column: position.character + 1 }
      const effect = checker.getTypeAtLocation(identifier) as ts.TypeReference
      const args = effect.typeArguments
      if (
        effect.symbol?.name !== "Effect" ||
        !args ||
        args.length < 3 ||
        !effect.symbol.declarations?.some((d) =>
          d.getSourceFile().fileName.includes("/effect/"),
        )
      )
        continue
      const requirementsType = args[2]!
      if (!(requirementsType.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown))) checkedProviders++
      const dependencies = requirementsType.isUnion()
        ? requirementsType.types
        : [requirementsType]
      for (const dependency of dependencies) {
        if (dependency.flags & ts.TypeFlags.Never) continue
        const symbol = dependency.aliasSymbol ?? dependency.symbol
        const name = symbol?.getName() ?? "unnamed Effect context requirement"
        const declarations = symbol?.declarations ?? []
        if (declarations.some(declaration => {
          const file = declaration.getSourceFile().fileName
          return file === path.join(root, "src/settings.ts") || name === "Scope" && /\/effect\/.*\/Scope\./.test(file)
        })) continue
        const identities = declarations.flatMap(declaration => {
          const relative = path.relative(root, declaration.getSourceFile().fileName).split(path.sep)
          const [src, collection, feature, folder, direction] = relative
          return src === "src" && collection === "modules" && folder === "ports" && (direction === "inbound" || direction === "outbound")
            ? [`port:${feature}/${direction}/${name}`] : []
        })
        const matches = ports.filter(port => identities.includes(String(port.id)))
        if (matches.length !== 1) {
          diagnostics.push({
            rule: "groot.requirement.unresolved",
            severity: "error",
            message: `Cannot resolve required port ${name}`,
            entityId: provider.id,
            source,
            chain: [provider.id],
          })
          continue
        }
        const portId = String(matches[0]!.id)
        const owner = modules.find(module => module.id === provider.moduleId)
        const targetModule = modules.find(module => module.id === matches[0]!.moduleId)
        if (owner !== targetModule && (!owner?.imports.includes(targetModule?.id ?? "") || !targetModule?.exports.includes(portId))) {
          diagnostics.push({
            rule: "groot.requirement.visibility", severity: "error",
            message: `Required port ${portId} must be exported by its module and imported by ${owner?.id}`,
            entityId: provider.id, source, chain: [provider.id, portId],
          })
          continue
        }
        const requirementId = `requirement:${String(provider.id).slice(9)}/provider/${portId.slice(5)}`
        requirements.push({
          id: requirementId,
          consumerId: provider.id,
          portId,
          source,
          evidence: "native",
        })
      }
    }
  }
  const targetsByPort = new Map<string, string[]>()
  for (const entry of [...providers.filter(p => p.kind !== "candidate"), ...families]) {
    for (const portId of entry.portIds as string[]) {
      const candidates = targetsByPort.get(portId) ?? []
      candidates.push(String(entry.id))
      targetsByPort.set(portId, candidates)
    }
  }
  for (const requirement of requirements) {
    if (bindings.some(binding => binding.requirementId === requirement.id)) continue
    const candidates = [...new Set(targetsByPort.get(String(requirement.portId)) ?? [])].sort()
    if (candidates.length === 1) {
      bindings.push({ requirementId: requirement.id, targetId: candidates[0], source: requirement.source })
    } else {
      const ambiguous = candidates.length > 1
      diagnostics.push({
        rule: ambiguous ? "groot.binding.ambiguous" : "groot.binding.unresolved", severity: "error",
        message: ambiguous ? `Multiple providers bind ${requirement.portId}` : `Missing provider for ${requirement.portId}`,
        entityId: requirement.consumerId, source: requirement.source,
        chain: [requirement.consumerId, requirement.portId, ...candidates],
      })
    }
  }
  for (const [portId, targets] of targetsByPort) {
    const candidates = [...new Set(targets)].sort()
    if (candidates.length < 2 || requirements.some(requirement => requirement.portId === portId)) continue
    const conflicting = [...providers, ...families].find(entry => entry.id === candidates[1])
    diagnostics.push({
      rule: "groot.binding.ambiguous", severity: "error",
      message: `Multiple providers bind ${portId}`,
      entityId: portId, source: conflicting?.source,
      chain: [portId, ...candidates],
    })
  }
  const edges = new Map<string, string[]>()
  const connect = (from: string, to: string) => {
    const targets = edges.get(from) ?? []
    if (!targets.includes(to)) targets.push(to)
    edges.set(from, targets)
  }
  for (const module of modules) for (const target of module.imports) connect(module.id, target)
  for (const binding of bindings) {
    const requirement = requirements.find(item => item.id === binding.requirementId)
    if (requirement && typeof binding.targetId === "string") connect(String(requirement.consumerId), binding.targetId)
  }
  for (const family of families)
    for (const candidate of family.candidates as { providerId: string }[]) connect(String(family.id), candidate.providerId)
  const paths = new Map<string, string[]>()
  const queue = [...routes, ...tools].map(({ id }) => String(id)).sort()
  for (const id of queue) paths.set(id, [id])
  for (let i = 0; i < queue.length; i++) {
    const id = queue[i]!
    for (const next of (edges.get(id) ?? []).slice().sort()) {
      if (paths.has(next)) continue
      paths.set(next, [...paths.get(id)!, next])
      queue.push(next)
    }
  }
  for (const diagnostic of diagnostics) {
    const chain = diagnostic.chain as string[] | undefined
    const prefix = chain?.length ? paths.get(chain[0]!) : undefined
    if (prefix && chain) diagnostic.chain = [...new Set([...prefix, ...chain])]
  }

  const active = new Set<string>(), visited = new Set<string>(), stack: string[] = []
  function cycle(id: string) {
    if (active.has(id)) {
      const chain = stack.slice(stack.indexOf(id))
      const last = chain.at(-1)
      const closing = requirements.find(requirement => requirement.consumerId === last &&
        bindings.some(binding => binding.requirementId === requirement.id && binding.targetId === id))
      const provider = providers.find(entry => entry.id === id)
      diagnostics.push({
        rule: id.startsWith("module:") ? "groot.module.cycle" : "groot.graph.cycle", severity: "error",
        message: `Dependency cycle: ${[...chain, id].join(" -> ")}`,
        entityId: id, chain, source: closing?.source ?? provider?.source,
      })
      return
    }
    if (visited.has(id)) return
    active.add(id)
    stack.push(id)
    for (const next of edges.get(id) ?? []) cycle(next)
    stack.pop()
    active.delete(id)
    visited.add(id)
  }
  for (const id of [...edges.keys()].sort()) cycle(id)
  const sortById = (a: Record<string, unknown>, b: Record<string, unknown>) =>
    String(a.id ?? a.requirementId) < String(b.id ?? b.requirementId)
      ? -1
      : String(a.id ?? a.requirementId) > String(b.id ?? b.requirementId)
        ? 1
        : 0
  requirements.sort(sortById)
  bindings.sort(sortById)
  projectTransportSchemas(root,routes,tools,operations,errors,types,nativeHandlerContracts,typedHandlerContracts, projectionProgram, reader)
  // Native discovery can certify an inventory only when the application and
  // generated host agree. A missing declaration is not an empty declaration.
  const knownHosts = checkedEntry && declarations !== undefined
  const external = [...routes, ...tools]
  const knownOperations = knownHosts && declarations.custom.length === 0 &&
    staticOperations && runnerCount === 1 && operationLists === 1 &&
    external.length === declarations.registrations.length && declarations.registrations.every(reg => {
      const id = `${reg.transport === "http" ? "route" : "tool"}:${reg.feature}/${reg.name}`
      const registered = external.find(record => record.id === id)
      const address = registered?.[reg.transport === "http" ? "path" : "name"] as { kind?: string } | undefined
      const consumers = requirements.filter(requirement => requirement.consumerId === id)
      return (address?.kind === "literal" || address?.kind === "config") &&
        reg.uses.length === consumers.length && reg.uses.every(port =>
          consumers.some(requirement => requirement.portId === `port:${reg.feature}/inbound/${port}`))
    })
  const checkedGraph = knownModules && checkedSources && !familyIncomplete && !diagnostics.length
  const knownPorts = checkedGraph && knownPortShapes
  const knownProviders = checkedGraph && checkedProviders === providers.length
  const knownRequirements = knownPorts && knownProviders && knownOperations
  const knownBindings = knownRequirements && requirements.every(requirement =>
    bindings.filter(binding => binding.requirementId === requirement.id).length === 1)
  const knownTypes = knownPorts && knownOperations && types.every(type => type.kind !== "unknown")
  const knownErrors = checkedSources && knownOperations && modules.every(module =>
    fs.existsSync(path.join(moduleRoot, module.id.slice(7), "errors.ts")))
  const inventory = {
    modules: knownModules && checkedSources, ports: knownPorts, providers: knownProviders,
    requirements: knownRequirements, bindings: knownBindings, families: checkedGraph,
    types: knownTypes, operations: knownOperations, hosts: knownHosts,
    routes: knownOperations, tools: knownOperations, errors: knownErrors,
  }
  const incomplete = Object.entries(inventory).filter(([, known]) => !known).map(([section]) => section)
  return {
    incomplete,
    modules,
    ports: ports.sort(sortById),
    providers,
    requirements,
    bindings,
    families,
    types: types.sort(sortById),
    operations,
    hosts,
    routes,
    tools,
    errors,
    diagnostics,
  }
}
if (
  process.argv[1] &&
  fs.existsSync(process.argv[1]) &&
  fs.realpathSync(process.argv[1]) ===
    fs.realpathSync(fileURLToPath(import.meta.url))
) {
  try {
    if (!process.argv[2]) throw new Error("usage: model-cli.ts <project-dir>")
    process.stdout.write(JSON.stringify(model(process.argv[2])) + "\n")
  } catch (error) {
    console.error(error instanceof Error ? error.message : error)
    process.exitCode = 1
  }
}
