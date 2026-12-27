import * as fs from "node:fs"
import { spawnSync } from "node:child_process"
import { createHash } from "node:crypto"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import ts from "typescript"
import { nativeTransports } from "./native-transports.ts"
import { model } from "./model-cli.ts"
import { memoryStore, postgresAdapter, storeMethods } from "./postgres-scaffold.ts"

type Family = {
  feature: string
  name: string
  ports: { symbol: string; file: string }[]
  candidates: string[]
  default: string
}
type Item = {
  feature: string
  name: string
  http: boolean
  mcp: boolean
  uses?: string[]
  controller?: string
  transport?: "http" | "mcp"
}
const runtime = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../../../runtimes/typescript",
)
const slug = /^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/
const byOperation = (a: Item, b: Item) =>
  `${a.feature}/${a.name}` < `${b.feature}/${b.name}`
    ? -1
    : `${a.feature}/${a.name}` > `${b.feature}/${b.name}`
      ? 1
      : 0
const pascal = (s: string) =>
  s
    .split("-")
    .map((x) => x[0]!.toUpperCase() + x.slice(1))
    .join("")
function write(file: string, content: string, overwrite = true) {
  fs.mkdirSync(path.dirname(file), { recursive: true })
  if (overwrite || !fs.existsSync(file)) fs.writeFileSync(file, content)
}
function digest(content: string) {
  return createHash("sha256").update(content).digest("hex")
}
let generated: Record<string, string> = {}
let serviceRequirements: { feature: string; name: string; ports: { symbol: string; file: string }[] } | undefined
let checkingWire = false
let validatingWire = false
function generatedWrite(root: string, file: string, content: string) {
  if (checkingWire) {
    if (!fs.existsSync(file) || fs.readFileSync(file, "utf8") !== content)
      throw new Error(
        `stale wiring: ${path.relative(root, file)}; run groot wire`,
      )
  } else write(file, content)
  generated[path.relative(root, file)] = digest(content)
}
function editableModule(rel: string) {
  return /^src\/modules\/[^/]+\/(module|services|errors)\.ts$/.test(rel)
}

// A generated Shape<typeof Port> is a true alias. An independently declared
// interface is a distinct authorization capability even if one provider serves both.
function isPortAlias(file: string, symbol: string, targetFile: string, targetSymbol: string): boolean {
  if (!fs.existsSync(file)) return false
  const source = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true)
  const declaration = source.statements.find(node => ts.isClassDeclaration(node) && node.name?.text === symbol)
  if (!declaration || !ts.isClassDeclaration(declaration)) return false
  const expression = declaration.heritageClauses?.[0]?.types[0]?.expression
  if (!expression || !ts.isCallExpression(expression) || !ts.isCallExpression(expression.expression)) return false
  const shape = expression.expression.typeArguments?.[1]
  if (!shape || !ts.isTypeReferenceNode(shape) || !shape.typeName.getText(source).endsWith(".Service.Shape") || shape.typeArguments?.length !== 1) return false
  const query = shape.typeArguments[0]
  if (!query || !ts.isTypeQueryNode(query) || !ts.isIdentifier(query.exprName)) return false
  const localName = query.exprName.text
  return source.statements.some(node => ts.isImportDeclaration(node) && ts.isStringLiteral(node.moduleSpecifier) && node.moduleSpecifier.text === `./${targetFile}.js` && !!node.importClause?.namedBindings && ts.isNamedImports(node.importClause.namedBindings) && node.importClause.namedBindings.elements.some(item => item.name.text === localName && (item.propertyName?.text ?? item.name.text) === targetSymbol))
}

function writeModule(root: string, file: string, content: string) {
  const rel = path.relative(root, file)
  if (!fs.existsSync(file)) {
    writeTracked(root, file, content)
    return
  }
  let original = fs.readFileSync(file, "utf8")
  if (digest(original) === generated[rel]) {
    writeTracked(root, file, content)
    return
  }
  const parse = (text: string) => ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true)
  const desired = parse(content)
  const existing = parse(original)
  const calls = (source: ts.SourceFile) => {
    const result: ts.CallExpression[] = []
    const walk = (node: ts.Node) => {
      if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression) && node.expression.name.text === "services")
        result.push(node)
      ts.forEachChild(node, walk)
    }
    walk(source)
    return result
  }
  const [template] = calls(desired)
  if (!template) return
  const targets = calls(existing)
  if (targets.length !== 1)
    throw new Error(`Cannot safely update editable declaration ${rel}; expected one Groot.services call`)
  const target = targets[0]!
  const printer = ts.createPrinter({ removeComments: true })
  const print = (node: ts.Node, source: ts.SourceFile) => printer.printNode(ts.EmitHint.Unspecified, node, source)
  const declarations = new Set(target.arguments.map(node => print(node, existing)))
  const additions = template.arguments.filter(node => !declarations.has(print(node, desired)))
  if (!additions.length) return
  const bindings = new Map<string, string>()
  function importBindings(statement: ts.ImportDeclaration) {
    const clause = statement.importClause
    if (!clause || !ts.isStringLiteral(statement.moduleSpecifier)) return []
    const packageName = statement.moduleSpecifier.text
    const result: [string, string][] = clause.name ? [[clause.name.text, `${packageName}#default`]] : []
    if (clause.namedBindings && ts.isNamedImports(clause.namedBindings))
      for (const element of clause.namedBindings.elements)
        result.push([element.name.text, `${packageName}#${element.propertyName?.text ?? element.name.text}`])
    else if (clause.namedBindings) result.push([clause.namedBindings.name.text, `${packageName}#*`])
    return result
  }
  for (const statement of existing.statements.filter(ts.isImportDeclaration))
    for (const [local, source] of importBindings(statement)) bindings.set(local, source)
  const additionalImports: string[] = []
  for (const statement of desired.statements.filter(ts.isImportDeclaration)) {
    const imported = importBindings(statement)
    const missing = imported.filter(([local, source]) => {
      const originalSource = bindings.get(local)
      if (originalSource && originalSource !== source) throw new Error(`Conflicting import ${local} in ${rel}`)
      return !originalSource
    })
    if (!missing.length) continue
    if (missing.length === imported.length) additionalImports.push(statement.getText(desired))
    else {
      const names = missing.map(([local, source]) => {
        const exported = source.slice(source.lastIndexOf("#") + 1)
        return exported === local ? local : `${exported} as ${local}`
      })
      additionalImports.push(`import { ${names.join(", ")} } from ${statement.moduleSpecifier.getText(desired)}`)
    }
  }
  const end = target.arguments.end
  const separator = target.arguments.length && !target.arguments.hasTrailingComma ? "," : ""
  original = original.slice(0, end) + separator + "\n    " +
    additions.map(node => node.getText(desired)).join(",\n    ") + original.slice(end)
  write(file, (additionalImports.length ? additionalImports.join("\n") + "\n" : "") + original)
  // Keep editable declarations outside the generated ownership ledger.
  delete generated[rel]
}
function writeTracked(root: string, file: string, content: string) {
  write(file, content)
  generated[path.relative(root, file)] = digest(content)
}
function addNativeRegistration(root: string, item: Item, transport: "http" | "mcp") {
  const native = nativeTransports(root); if (!native) return
  if (native.registrations.some(r => r.feature === item.feature && r.name === item.name && r.transport === transport)) throw new Error("native registration already exists")
  const array = native.arrays.get(transport)
  if (!array) throw new Error(`transport ${transport} is not declared in bootstrap`)
  const target = path.join(root, "src/modules", item.feature, "adapters/inbound", transport, "registrations.ts")
  const alias = `Registrations_${item.feature.replaceAll("-", "_")}_${transport}`
  const record = JSON.stringify({ feature: item.feature, name: item.name, uses: item.uses ?? [pascal(item.name)], ...(item.controller ? { controller: item.controller } : {}) })
  if (!fs.existsSync(target)) {
    write(target, `export const Registrations = [${record}] as const\n`)
    const text = fs.readFileSync(native.file, "utf8"), at = array.getEnd() - 1
    const prefix = `import { Registrations as ${alias} } from "../modules/${item.feature}/adapters/inbound/${transport}/registrations.js"\n`
    write(native.file, prefix + text.slice(0, at) + (array.elements.length ? ", " : "") + `...${alias}` + text.slice(at))
  } else {
    const source = ts.createSourceFile(target, fs.readFileSync(target, "utf8"), ts.ScriptTarget.Latest, true)
    const variable = source.statements.filter(ts.isVariableStatement).flatMap(s => [...s.declarationList.declarations]).find(d => ts.isIdentifier(d.name) && d.name.text === "Registrations")
    let init = variable?.initializer; if (init && ts.isAsExpression(init)) init = init.expression
    if (!init || !ts.isArrayLiteralExpression(init)) throw new Error("unsupported module registrations")
    const text = fs.readFileSync(target, "utf8"), at = init.getEnd() - 1
    write(target, text.slice(0, at) + (init.elements.length ? ", " : "") + record + text.slice(at))
  }
}
function reconcileNative(root: string, items: Item[]): Item[] {
  const native = nativeTransports(root); if (!native) return items
  const result = items.map(item => ({ ...item, http: false, mcp: false }))
  for (const registration of native.registrations) {
    const item = result.find(item => item.feature === registration.feature && item.name === registration.name && item.transport === registration.transport) ?? result.find(item => item.feature === registration.feature && item.name === registration.name && !item.transport)
    if (!item) throw new Error(`native operation ${registration.feature}/${registration.name} requires an existing handler`)
    const expected = item.uses ?? [pascal(item.name)]
    if (JSON.stringify(expected) !== JSON.stringify(registration.uses) || item.controller !== registration.controller) throw new Error(`native operation ${registration.feature}/${registration.name} does not match its handler`)
    item[registration.transport] = true
  }
  return result
}
function applicationModules(root: string, requested: readonly string[], update: boolean): string[] {
  const file = path.join(root, "src/bootstrap/application.ts")
  if (!fs.existsSync(file)) return [...requested]
  let text = fs.readFileSync(file, "utf8")
  let source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true)
  const parsed = () => {
    if ((source as ts.SourceFile & { parseDiagnostics?: readonly ts.Diagnostic[] }).parseDiagnostics?.length) throw new Error("invalid native application source")
    const imports = new Map<string, string>()
    for (const statement of source.statements) if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier)) {
      const match = /^\.\.\/modules\/([^/]+)\/module\.js$/.exec(statement.moduleSpecifier.text)
      if (match && statement.importClause?.namedBindings && ts.isNamedImports(statement.importClause.namedBindings)) for (const item of statement.importClause.namedBindings.elements) if ((item.propertyName?.text ?? item.name.text) === "Module") imports.set(item.name.text, match[1]!)
    }
    const runtimeImports = new Map<string, string>()
    let transportsLocal: string | undefined
    for (const statement of source.statements) if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier) && statement.importClause?.namedBindings && ts.isNamedImports(statement.importClause.namedBindings)) for (const item of statement.importClause.namedBindings.elements) {
      if (statement.moduleSpecifier.text === "@groot/typescript-runtime") runtimeImports.set(item.name.text, item.propertyName?.text ?? item.name.text)
      if (statement.moduleSpecifier.text === "./transports.js" && (item.propertyName?.text ?? item.name.text) === "Transports") transportsLocal = item.name.text
    }
    const declarations = source.statements.filter(ts.isVariableStatement).filter(s => s.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword) && (s.declarationList.flags & ts.NodeFlags.Const)).flatMap(s => [...s.declarationList.declarations]).filter(d => ts.isIdentifier(d.name) && d.name.text === "Application")
    if (declarations.length !== 1) throw new Error("expected one exported Application declaration")
    const initializer = declarations[0]!.initializer
    if (!initializer || !ts.isCallExpression(initializer) || !ts.isPropertyAccessExpression(initializer.expression) || !ts.isIdentifier(initializer.expression.expression) || runtimeImports.get(initializer.expression.expression.text) !== "Groot" || initializer.expression.name.text !== "application" || initializer.arguments.length !== 1 || !ts.isObjectLiteralExpression(initializer.arguments[0]!)) throw new Error("unsupported application bootstrap declaration")
    let modules: ts.ArrayLiteralExpression | undefined, transports: ts.Expression | undefined
    const seenProperties = new Set<string>()
    for (const prop of initializer.arguments[0]!.properties) {
      if (ts.isShorthandPropertyAssignment(prop) && ["access", "limits", "readiness", "telemetry"].includes(prop.name.text)) {
        if (seenProperties.has(prop.name.text) || prop.objectAssignmentInitializer) throw new Error("unsupported application bootstrap property")
        seenProperties.add(prop.name.text)
        continue
      }
      if (!ts.isPropertyAssignment(prop) || !ts.isIdentifier(prop.name) || !["name", "modules", "transports", "access", "limits", "readiness", "telemetry"].includes(prop.name.text) || seenProperties.has(prop.name.text)) throw new Error("unsupported application bootstrap property")
      seenProperties.add(prop.name.text)
      if (prop.name.text === "name" && (!ts.isStringLiteral(prop.initializer) || !slug.test(prop.initializer.text))) throw new Error("invalid application name")
      if (prop.name.text === "modules" && ts.isArrayLiteralExpression(prop.initializer)) modules = prop.initializer
      if (prop.name.text === "transports") transports = prop.initializer
    }
    if (!["name", "modules", "transports"].every(name => seenProperties.has(name))) throw new Error("incomplete application bootstrap declaration")
    if (!modules || !transports || !ts.isIdentifier(transports) || !transportsLocal || transports.text !== transportsLocal) throw new Error("unsupported application bootstrap declaration")
    const names = modules.elements.map(element => { if (!ts.isIdentifier(element) || !imports.has(element.text)) throw new Error("unsupported application module reference"); return imports.get(element.text)! })
    if (new Set(names).size !== names.length) throw new Error("duplicate application module")
    return { modules, names }
  }
  let state = parsed()
  const missing = requested.filter(name => !state.names.includes(name))
  if (missing.length && !update) throw new Error(`application is missing module ${missing[0]}`)
  if (missing.length) {
    const aliases = missing.map(name => `Module_${name.replaceAll("-", "_")}`)
    if (aliases.some(alias => new RegExp(`\\b${alias}\\b`).test(text))) throw new Error("application module alias collision")
    const prefix = missing.map((name, i) => `import { Module as ${aliases[i]} } from "../modules/${name}/module.js"\n`).join("")
    const at = state.modules.getEnd() - 1
    text = prefix + text.slice(0, at) + (state.modules.elements.length ? ", " : "") + aliases.join(", ") + text.slice(at)
    write(file, text)
    source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true); state = parsed()
  }
  return state.names
}
function render(root: string, items: Item[], wiringOnly = false, preparingWire = false) {
  const moduleDir = path.join(root, "src/modules")
  const familyManifest = path.join(root, ".groot-families.json")
  const families = fs.existsSync(familyManifest)
    ? (JSON.parse(fs.readFileSync(familyManifest, "utf8")) as Family[])
    : []
  const configs = fs.existsSync(moduleDir)
    ? fs
        .readdirSync(moduleDir, { withFileTypes: true })
        .filter(
          (d) =>
            d.isDirectory() &&
            fs.existsSync(path.join(moduleDir, d.name, "config.ts")),
        )
        .map((d) => d.name)
        .sort()
    : []
  const adapterGroups = fs.existsSync(moduleDir) ? fs.readdirSync(moduleDir, { withFileTypes: true })
    .filter(item => item.isDirectory()).flatMap(item => {
      const folder = path.join(moduleDir, item.name, "families")
      return fs.existsSync(folder) ? fs.readdirSync(folder).filter(file => file.endsWith("-postgres-config.ts"))
        .map(file => ({ feature: item.name, file })) : []
    }).sort((a, b) => a.feature.localeCompare(b.feature) || a.file.localeCompare(b.file)) : []
  const names = new Set<string>(); let scoped = false
  for (const feature of configs) {
    const file = path.join(moduleDir, feature, "config.ts")
    const parsed = ts.createSourceFile(
      file,
      fs.readFileSync(file, "utf8"),
      ts.ScriptTarget.Latest,
      true,
    )
    const declarations = parsed.statements
      .filter(ts.isVariableStatement)
      .flatMap((s) =>
        s.modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword)
          ? [...s.declarationList.declarations]
          : [],
      )
      .filter((d) => ts.isIdentifier(d.name) && d.name.text === "Settings")
    if (declarations.length !== 1)
      throw new Error(`${file}: expected exported Settings`)
    const init = declarations[0]!.initializer
    if (!init || !ts.isCallExpression(init) || !init.arguments[1] || !ts.isObjectLiteralExpression(init.arguments[1])) throw new Error(`${file}: expected static settings fields`)
    for (const property of init.arguments[1].properties) {
      if (!ts.isPropertyAssignment(property) || !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name))) throw new Error(`${file}: expected explicit settings field`)
      if (names.has(property.name.text)) scoped = true
      names.add(property.name.text)
    }
  }
  for (const family of families) { const name = `${family.name.replaceAll("-", "_")}Provider`; if (names.has(name)) scoped = true; names.add(name) }
  const configImports = configs
    .map(
      (feature, i) =>
        `import { Settings as Group${i} } from "./modules/${feature}/config.js"`,
    )
    .join("\n")
  const familyConfigImports = families
    .map(
      (family, i) =>
        `import { Settings as FamilyGroup${i} } from "./modules/${family.feature}/families/${family.name}-config.js"`,
    )
    .join("\n")
  const adapterConfigImports = adapterGroups.map(({ feature, file }, i) =>
    `import { Settings as AdapterGroup${i} } from "./modules/${feature}/families/${file.slice(0, -3)}.js"`
  ).join("\n")
  const groupNames = [
    ...configs.map((feature, i) => scoped ? `Config.namespace("${feature}", Group${i})` : `Group${i}`),
    ...families.map((family, i) => scoped ? `Config.namespace("${family.feature}", FamilyGroup${i})` : `FamilyGroup${i}`),
    ...adapterGroups.map(({ feature }, i) => scoped ? `Config.namespace("${feature}", AdapterGroup${i})` : `AdapterGroup${i}`),
  ]
  const schema = groupNames.length
    ? `Config.combine(${groupNames.join(", ")})`
    : `Config.group("app", {})`
  const scopedExports = configs.map((feature, i) => `export { Group${i} as ModuleSchema${i} }\nexport class ${pascal(feature)}Settings extends Context.Service<${pascal(feature)}Settings, Config.ConfigService<typeof Group${i}.fields>>()(${JSON.stringify(feature + "Settings")}) {}`).join("\n")
  generatedWrite(
    root,
    path.join(root, "src/settings.ts"),
    `import * as Context from "effect/Context"\nimport { Config } from "@groot/typescript-runtime"\n${configImports}\n${familyConfigImports}\n${adapterConfigImports}\nexport const Schema = ${schema}\n${scopedExports}\nexport class Settings extends Context.Service<Settings, Config.ConfigService<typeof Schema.fields>>()("Settings") {}\n`,
  )

  const adapterFile = path.join(root, ".groot-adapters.json")
  const adapters = fs.existsSync(adapterFile)
    ? (JSON.parse(fs.readFileSync(adapterFile, "utf8")) as {
        feature: string
        name: string
        port: string
        portFile: string
      }[])
    : []
  const bindingFile = path.join(root, ".groot-port-bindings.json")
  const portBindings = fs.existsSync(bindingFile) ? JSON.parse(fs.readFileSync(bindingFile, "utf8")) as {feature:string; port:string; portFile:string; implementation:string; implementationFile:string}[] : []
  let features = [
    ...new Set([
      ...items.map((x) => x.feature),
      ...adapters.map((a) => a.feature),
      ...families.map((f) => f.feature),
      ...portBindings.map(b => b.feature),
    ]),
  ].sort()
  features = applicationModules(root, features, !wiringOnly).sort()
  if (!wiringOnly)
    for (const feature of features) {
      if (!items.some(x => x.feature === feature) && !adapters.some(a => a.feature === feature) && !families.some(f => f.feature === feature)) continue
      const services = items.filter((x) => x.feature === feature && !x.uses)
      const dir = path.join(root, "src/modules", feature)
      for (const item of services) {
        const symbol = pascal(item.name)
        write(
          path.join(dir, "app", `${item.name}.ts`),
          serviceRequirements?.feature === feature && serviceRequirements.name === item.name
            ? `import * as Effect from "effect/Effect"\n${serviceRequirements.ports.map(port => `import { ${port.symbol} } from "../ports/outbound/${port.file}.js"`).join("\n")}\nexport const ${symbol}Service = Effect.gen(function* () {\n${serviceRequirements.ports.map(port => `  yield* ${port.symbol}`).join("\n")}\n  return { execute: (value: string) => Effect.succeed(value) }\n})\n`
            : `import * as Effect from "effect/Effect"\nexport const ${symbol}Service = Effect.succeed({ execute: (value: string) => Effect.succeed(value) })\n`,
          false,
        )
        write(
          path.join(root, "test", `${feature}-${item.name}.test.mjs`),
          serviceRequirements?.feature === feature && serviceRequirements.name === item.name
            ? `import { test } from "node:test"\nimport assert from "node:assert/strict"\nimport * as Effect from "effect/Effect"\n${serviceRequirements.ports.map(port => `import { ${port.symbol} } from "../dist/modules/${feature}/ports/outbound/${port.file}.js"`).join("\n")}\nimport { ${symbol}Service } from "../dist/modules/${feature}/app/${item.name}.js"\ntest("${feature}/${item.name} operation", async () => {\n  let operation = Effect.flatMap(${symbol}Service, service => service.execute("example"))\n${serviceRequirements.ports.map(port => `  operation = Effect.provideService(operation, ${port.symbol}, {})`).join("\n")}\n  assert.equal(await Effect.runPromise(operation), "example")\n})\n`
            : `import { test } from "node:test"\nimport assert from "node:assert/strict"\nimport * as Effect from "effect/Effect"\nimport { ${symbol}Service } from "../dist/modules/${feature}/app/${item.name}.js"\ntest("${feature}/${item.name} operation", async () => {\n  const result = await Effect.runPromise(Effect.flatMap(${symbol}Service, service => service.execute("example")))\n  assert.equal(result, "example")\n})\n`,
          false,
        )
        write(
          path.join(dir, "ports", "inbound", `${item.name}.ts`),
          `import * as Context from "effect/Context"\nimport type * as Effect from "effect/Effect"\nexport class ${symbol} extends Context.Service<${symbol}, { execute(value: string): Effect.Effect<string, unknown> }>()("${feature}/${symbol}") {}\n`,
          false,
        )
      }
      const featureAdapters = adapters.filter((a) => a.feature === feature)
      const featureFamilies = families.filter((f) => f.feature === feature)
      const bindings = portBindings.filter(b => b.feature === feature)
      const imports =
        services
          .map(
            (x) =>
              `import { ${pascal(x.name)}Service } from "./app/${x.name}.js"\nimport { ${pascal(x.name)} } from "./ports/inbound/${x.name}.js"`,
          )
          .join("\n") +
        featureAdapters
          .map(
            (a) =>
              `\nimport { ${pascal(a.name)} } from "./adapters/outbound/${a.name}.js"\nimport { ${a.port} } from "./ports/outbound/${a.portFile}.js"`,
          )
          .join("") +
        featureFamilies
          .map(
            (f) =>
              `\nimport { Config } from "@groot/typescript-runtime"\nimport { Settings } from "../../settings.js"\n${f.ports.map((p) => `import { ${p.symbol} } from "./ports/outbound/${p.file}.js"`).join("\n")}\n${f.candidates.map((c) => `import { ${pascal(c)} } from "./adapters/outbound/${c}.js"`).join("\n")}`,
          )
          .join("") + bindings.map(b => `\nimport { ${b.port} } from "./ports/inbound/${b.portFile}.js"${services.some(s => `${pascal(s.name)}Service` === b.implementation) ? "" : `\nimport { ${b.implementation} } from "./app/${b.implementationFile}.js"`}`).join("")
      const declarations = services
        .map(
          (x) =>
            `    Groot.provide(${pascal(x.name)}Service).as(${[pascal(x.name), ...bindings.filter(b => b.implementation === `${pascal(x.name)}Service`).map(b => b.port)].join(", ")})`,
        )
        .concat(
          featureAdapters.map(
            (a) => `    Groot.provide(${pascal(a.name)}).as(${a.port})`,
          ),
        )
        .concat(bindings.filter(b => !services.some(s => `${pascal(s.name)}Service` === b.implementation)).map(b => `    Groot.provide(${b.implementation}).as(${b.port})`))
        .concat(
          featureFamilies.map(
            (f) =>
              `    Groot.family("${f.name}").as(${f.ports.map((p) => p.symbol).join(", ")}).providers(${f.candidates.map((c) => `Groot.provide(${pascal(c)}).named("${c}")`).join(", ")}).select(Config.selector(Settings, "${scoped ? f.feature + "." : ""}${f.name.replaceAll("-", "_")}Provider", "${f.feature.replaceAll("-", "_")}.${f.name.replaceAll("-", "_")}.provider"))`,
          ),
        )
        .join(",\n")
      const moduleFile = path.join(dir, "module.ts"),
        servicesFile = path.join(dir, "services.ts")
      if (
        fs.existsSync(servicesFile) && fs.existsSync(moduleFile) && /["']\.\/services\.(?:js|ts)["']/.test(fs.readFileSync(moduleFile, "utf8"))
      ) {
        writeModule(
          root,
          servicesFile,
          `import { Groot } from "@groot/typescript-runtime"\n${imports}\nexport const Services = Groot.services(\n${declarations}\n)\n`,
        )
        writeModule(
          root,
          moduleFile,
          `import { Groot } from "@groot/typescript-runtime"\nimport { Services } from "./services.js"\nexport const Module = Groot.module({ name: "${feature}", services: Services })\n`,
        )
      } else
        writeModule(
          root,
          moduleFile,
          `import { Groot } from "@groot/typescript-runtime"\n${imports}\nexport const Module = Groot.module({ name: "${feature}", services: Groot.services(\n${declarations}\n  ) })\n`,
        )
    }
  if (!wiringOnly) {
    const groups = new Map<string, Item[]>()
    for (const item of items)
      if (item.uses && item.controller) {
        const transport = item.transport ?? (item.http ? "http" : "mcp"),
          id = `${item.feature}/${transport}/${item.controller}`
        const list = groups.get(id) ?? []
        list.push(item)
        groups.set(id, list)
      }
    for (const [id, group] of groups) {
      const [feature, transport, controller] = id.split("/") as [
        string,
        string,
        string,
      ]
      const filename = controller.replace(
        /[A-Z]/g,
        (ch, index) => (index ? "-" : "") + ch.toLowerCase(),
      )
      const content =
        group
          .map((item) => {
            const symbol = pascal(item.name)
            return `export { handle as ${symbol[0]!.toLowerCase() + symbol.slice(1)}, declaredErrors as ${symbol[0]!.toLowerCase() + symbol.slice(1)}Errors } from "./${item.name}.js"`
          })
          .join("\n") + "\n"
      generatedWrite(
        root,
        path.join(
          root,
          "src/modules",
          feature,
          "adapters/inbound",
          transport,
          `${filename}.controller.ts`,
        ),
        content,
      )
    }
  }
  const imports = items
    .flatMap((x, i) => {
      const symbols = x.uses ?? [pascal(x.name)]
      return symbols.map((symbol, j) => {
        const service = items.find(
          (item) =>
            item.feature === x.feature &&
            !item.uses &&
            pascal(item.name) === symbol,
        )
        const slugName =
          service?.name ??
          symbol.replace(
            /[A-Z]/g,
            (ch, index) => (index ? "-" : "") + ch.toLowerCase(),
          )
        return `import { ${symbol} as Port${i}_${j} } from "./modules/${x.feature}/ports/inbound/${slugName}.js"`
      })
    })
    .join("\n")
  const handlerSchemas = items.map(item => {
    if (!item.uses) return undefined
    const transport = item.transport ?? (item.http ? "http" : "mcp")
    const file = path.join(root, "src/modules", item.feature, "adapters/inbound", transport, `${item.name}.ts`)
    if (!fs.existsSync(file)) throw new Error(`missing handler ${item.feature}/${item.name}`)
    const source = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true)
    const names = new Set<string>()
    for (const stmt of source.statements) if (ts.isVariableStatement(stmt) && stmt.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword)) for (const declaration of stmt.declarationList.declarations) if (ts.isIdentifier(declaration.name)) names.add(declaration.name.text)
    if (names.has("Input") !== names.has("Output") || names.has("Metadata") && !names.has("Input")) throw new Error(`handler ${item.feature}/${item.name} must export paired Input and Output schemas`)
    return names.has("Input") ? { transport, metadata: names.has("Metadata") } : undefined
  })
  const contractImports = items.flatMap((item, i) => {
    const schema = handlerSchemas[i]; if (!schema) return []
    return [`import { Input as Input${i}, Output as Output${i}${schema.metadata ? `, Metadata as Metadata${i}` : ""} } from "./modules/${item.feature}/adapters/inbound/${schema.transport}/${item.name}.js"`]
  }).join("\n")
  const resolvedMetadata = handlerSchemas.map((schema, i) => schema?.metadata ? `  const ResolvedMetadata${i} = ${items[i]![schema.transport]} && options.${schema.transport} ? yield* Config.resolveTransportMetadata(store.service, Metadata${i}) : {}` : "").filter(Boolean).join("\n")
  const transportChecks = items.map((item, i) => {
    const metadata = handlerSchemas[i]?.metadata ? `ResolvedMetadata${i}` : "{}"
    const defaultPath = JSON.stringify(`/v1/${item.feature}/${item.name}`)
    const defaultTool = JSON.stringify(`${item.feature}_${item.name}`.replaceAll("-", "_"))
    return `  if (${item.http} && options.http) registerTransport("http", (${metadata} as {method?: string}).method ?? "POST", (${metadata} as {path?: string}).path ?? ${defaultPath})\n  if (${item.mcp} && options.mcp) registerTransport("mcp", "", (${metadata} as {toolName?: string}).toolName ?? ${defaultTool})`
  }).join("\n")
  const handlers = items
    .flatMap((x, i) => {
      if (!x.uses) return []
      const transport = x.transport ?? (x.http ? "http" : "mcp")
      if (!x.controller)
        return [
          `import { handle as Handler${i}, declaredErrors as Declared${i} } from "./modules/${x.feature}/adapters/inbound/${transport}/${x.name}.js"`,
        ]
      const file = x.controller.replace(
        /[A-Z]/g,
        (ch, index) => (index ? "-" : "") + ch.toLowerCase(),
      )
      const symbol = pascal(x.name)
      const member = symbol[0]!.toLowerCase() + symbol.slice(1)
      return [
        `import { ${member} as Handler${i}, ${member}Errors as Declared${i} } from "./modules/${x.feature}/adapters/inbound/${transport}/${file}.controller.js"`,
      ]
    })
    .join("\n")
  const errorFeatures = features.filter((feature) =>
    fs.existsSync(path.join(root, "src/modules", feature, "errors.ts")),
  )
  const errorImports = errorFeatures
    .map(
      (feature) =>
        `import { Errors as Errors${pascal(feature)} } from "./modules/${feature}/errors.js"`,
    )
    .join("\n")
  const errorChecks = items
    .map((item, i) =>
      item.uses
        ? `  Fault.declare(${errorFeatures.includes(item.feature) ? `Errors${pascal(item.feature)}` : "[]"}, ${handlerSchemas[i]?.metadata ? `(Metadata${i} as { declaredErrors?: readonly string[] }).declaredErrors ?? Declared${i}` : `Declared${i}`})`
        : "",
    )
    .filter(Boolean)
    .join("\n")
  const moduleImports = features
    .map(
      (x, i) =>
        `import { Module as Module${i} } from "./modules/${x}/module.js"`,
    )
    .join("\n")
  const nativeBootstrap = fs.existsSync(path.join(root, "src/bootstrap/application.ts"))
  const layers = features.map((_, i) => `Module${i}`).join(", ")
  const scopedImports = configs.map((feature, i) => `${pascal(feature)}Settings, ModuleSchema${i}`).join(", ")
  const scopedLayers = configs.map((feature, i) => `Layer.succeed(${pascal(feature)}Settings, Config.scope(store.service, ModuleSchema${i}${scoped ? `, "${feature}"` : ""}))`).join(", ")

  let dependencyImports = "",
    dependencies = "",
    canPrune = false
  const hasRoots = items.some(item => item.http || item.mcp)
  let pruningFailure = "Cannot safely determine reachable providers; verify TypeScript dependencies and declarations"
  if (hasRoots && !preparingWire)
    try {
      const project = ts.readConfigFile(
        path.join(root, "tsconfig.json"),
        ts.sys.readFile,
      )
      if (!project.error) {
        const config = ts.parseJsonConfigFileContent(
          project.config,
          ts.sys,
          root,
        )
        const program = ts.createProgram(config.fileNames, {
          ...config.options,
          noEmit: true,
        })
        const compilerErrors = [...config.errors, ...ts.getPreEmitDiagnostics(program)]
          .filter(diagnostic => diagnostic.category === ts.DiagnosticCategory.Error)
          .filter(diagnostic => {
            if (!validatingWire || !diagnostic.file) return true
            // During repair this file still contains the temporary graph. The
            // subsequent check-wire validates the regenerated program in full.
            const composition = nativeBootstrap ? "src/bootstrap/composition.generated.ts" : "src/index.ts"
            return diagnostic.file.fileName !== path.join(root, composition)
          })
        if (compilerErrors.length) {
          const diagnostic = compilerErrors[0]!
          const start = diagnostic.file && diagnostic.start !== undefined
            ? diagnostic.file.getLineAndCharacterOfPosition(diagnostic.start)
            : undefined
          const location = start && diagnostic.file
            ? `${path.relative(root, diagnostic.file.fileName)}:${start.line + 1}:${start.character + 1}: `
            : ""
          throw new Error(`${location}TypeScript TS${diagnostic.code}; run npm run typecheck for details`)
        }
        {
          const projection = model(root),
            imports = new Map<string, string>()
          const diagnostics = projection.diagnostics.filter(d => d.severity === "error")
          if (diagnostics.length) throw new Error(diagnostics.map(d => d.message).join("\n"))
          function alias(portId: string): string {
            const existing = imports.get(portId)
            if (existing) return existing
            const [feature, direction, symbol] = portId.slice(5).split("/") as [
              string,
              string,
              string,
            ]
            const folder = path.join(
              root,
              "src/modules",
              feature,
              "ports",
              direction,
            )
            const file = fs
              .readdirSync(folder)
              .find(
                (name) =>
                  name.endsWith(".ts") &&
                  fs
                    .readFileSync(path.join(folder, name), "utf8")
                    .includes(`class ${symbol} `),
              )
            if (!file)
              throw new Error(`cannot locate dependency port ${portId}`)
            const name = `Dependency${imports.size}`
            imports.set(portId, name)
            dependencyImports += `import { ${symbol} as ${name} } from "./modules/${feature}/ports/${direction}/${file.slice(0, -3)}.js"\n`
            return name
          }
          const rules: string[] = []
          for (const provider of projection.providers) {
            const requirements = projection.requirements.filter(
              (r) => r.consumerId === provider.id,
            )
            if (!requirements.length) continue
            const ports = provider.portIds as string[]
            if (!ports.length) throw new Error("provider has no ports")
            const candidate = projection.families.flatMap(f => f.candidates as { name: string; providerId: string }[]).find(c => c.providerId === provider.id)
            rules.push(
              `{ provider: ${alias(ports[0]!)}, ${candidate ? `candidate: ${JSON.stringify(candidate.name)}, ` : ""}requires: [${requirements.map((r) => alias(String(r.portId))).join(", ")}] }`,
            )
          }
          dependencies = rules.join(", ")
          canPrune = true
        }
      }
    } catch (error) {
      if (error instanceof Error) pruningFailure = error.message
      canPrune = false
      dependencyImports = ""
      dependencies = ""
    }
  if (hasRoots && !canPrune && (checkingWire || validatingWire)) throw new Error(pruningFailure)
  const rootPorts = items
    .flatMap((x, i) => {
      const tags = (x.uses ?? [pascal(x.name)])
        .map((_, j) => `Port${i}_${j}`)
        .join(", ")
      return [
        `...(${x.http} && options.http || ${x.mcp} && options.mcp ? [${tags}] : [])`,
      ]
    })
    .join(", ")
  const graphExpression = canPrune
    ? `Groot.reachable(${nativeBootstrap ? "Application.modules" : `[${layers}]`}, [${rootPorts}], [${dependencies}])`
    : `Groot.layer(...${nativeBootstrap ? "Application.modules" : `[${layers}]`})`

  const pruneCheck = hasRoots && !canPrune ? `  yield* Effect.fail(new Error("Cannot safely determine reachable providers; install dependencies and run groot wire"))` : ""
  const pinned = `pinned`
  const pinnedContext = configs.reduce((context, feature, i) => `Context.add(${context}, ${pascal(feature)}Settings, Config.scope(${pinned}, ModuleSchema${i}${scoped ? `, "${feature}"` : ""}))`, `Context.add(context, Settings, ${pinned})`)
  const entries = items
    .map((x, i) => {
      const effect = x.uses
        ? `Effect.gen(function* () { ${x.uses.map((_, j) => `const service${j} = yield* Port${i}_${j};`).join(" ")} return yield* Handler${i}(${x.uses.map((_, j) => `service${j}`).join(", ")}, value) })`
        : !x.http && !x.mcp ? `Effect.as(Port${i}_0, "")` : `Effect.flatMap(Port${i}_0, service => service.execute(value))`
      const dependencyIds = x.uses ? [...new Set(x.uses.map(symbol => {
        const direct = items.find(item => item.feature === x.feature && !item.uses && pascal(item.name) === symbol)
        const binding = portBindings.find(b => b.feature === x.feature && b.port === symbol)
        const target = direct ?? items.find(item => item.feature === x.feature && !item.uses && `${pascal(item.name)}Service` === binding?.implementation)
        if (!target) throw new Error(`cannot resolve operation dependency ${symbol}`)
        if (binding && !direct && !isPortAlias(path.join(root, "src/modules", x.feature, "ports/inbound", `${binding.portFile}.ts`), symbol, target.name, pascal(target.name))) return `operation:${x.feature}/${binding.portFile}`
        return `operation:${x.feature}/${target.name}`
      }))] : []
      const schema = handlerSchemas[i]
      const contract = schema ? `contract: { input: Input${i}, output: Output${i}${schema.metadata ? `, ...ResolvedMetadata${i}` : ""} }, ` : ""
      const declared = schema?.metadata ? `(Metadata${i} as { declaredErrors?: readonly string[] }).declaredErrors ?? Declared${i}` : `Declared${i}`
      const input = schema && x.uses ? `Parameters<typeof Handler${i}>[${x.uses.length}]` : "string"
      return `  { feature: "${x.feature}", name: "${x.name}", http: ${x.http} && options.http, mcp: ${x.mcp} && options.mcp, ${contract}${x.uses ? `dependencies: ${JSON.stringify(dependencyIds)}, faults: ${errorFeatures.includes(x.feature) ? `Errors${pascal(x.feature)}` : "[]"}, declaredErrors: ${declared}, ` : ""}execute: (value: ${input}) => Effect.flatMap(store.service.pin, pinned => Effect.provide(${effect}, ${pinnedContext})) }`
    })
    .join(",\n")
  const compositionFile = path.join(root, nativeBootstrap ? "src/bootstrap/composition.generated.ts" : "src/index.ts")
  if (nativeBootstrap && !fs.existsSync(path.join(root, "src/index.ts")) && !checkingWire) write(path.join(root, "src/index.ts"), `if (process.env.GROOT_MCP_STDIO === "1" || /^[tT](?:rue|RUE)?$/.test(process.env.GROOT_MCP_STDIO ?? "") || (!process.env.GROOT_MCP_STDIO && process.env.GROOT_MCP_TRANSPORT === "stdio")) console.log = (...values: unknown[]) => console.error(...values)\nawait import("./bootstrap/composition.generated.js")\n`)
  const entrySource = `import * as Effect from "effect/Effect"\nimport * as Layer from "effect/Layer"\nimport * as Context from "effect/Context"\nimport { Config, Fault, Groot, run, startupOptions } from "@groot/typescript-runtime"\nimport { Schema, Settings${scopedImports ? `, ${scopedImports}` : ""} } from "./settings.js"\n${imports}\n${handlers}\n${contractImports}\n${errorImports}\n${dependencyImports}\n${moduleImports}\nrun(Effect.gen(function* () {\n  const options = yield* Effect.sync(() => startupOptions())\n  const store = yield* Config.make(Schema, { directory: options.configDirectory, strict: true })\n  yield* Config.watch(store, 1000)\n${resolvedMetadata}\n  const transportKeys = new Set<string>()\n  const registerTransport = (transport: string, method: string, name: string) => { const key = JSON.stringify([transport, method, name]); if (transportKeys.has(key)) throw new Error("duplicate transport registration"); transportKeys.add(key) }\n${transportChecks}\n${errorChecks}\n${pruneCheck}\n  ${hasRoots ? `const graph = ${graphExpression}\n  const context = yield* Layer.build(Layer.provide(graph, Layer.mergeAll(Layer.succeed(Settings, store.service)${scopedLayers ? `, ${scopedLayers}` : ""})))\n  return { operations: [\n${entries}\n  ], http: options.http, mcp: options.mcp }` : "return { operations: [], http: options.http, mcp: options.mcp }"}\n})${nativeBootstrap ? ", { ...{ name: Application.name }, access: Application.access, limits: Application.limits, readiness: Application.readiness, telemetry: Application.telemetry, custom: Application.transports.custom }" : ""})\n`
  const adjusted = nativeBootstrap ? entrySource.replaceAll('"./modules/', '"../modules/').replaceAll('"./settings.js"', '"../settings.js"').replace('const options = yield* Effect.sync(() => startupOptions())', 'const options = yield* Effect.sync(() => startupOptions())\n  if (options.http && !Application.transports.http) throw new Error("deployment enables http but the application does not declare that host")\n  if (options.mcp && !Application.transports.mcp) throw new Error("deployment enables mcp but the application does not declare that host")') : entrySource
  generatedWrite(root, compositionFile, nativeBootstrap ? `import { Application } from "./application.js"\n${adjusted}` : adjusted)
}
function special(): boolean {
  const [action, kind, value, ...args] = process.argv.slice(2)
  if (action !== "generate" && action !== "refactor") return false
  const transportWithOptions =
    action === "generate" &&
    (kind === "http" || kind === "mcp") &&
    args.length > 0
  if (
    !["module", "port", "config", "adapter", "error", "errors"].includes(
      kind ?? "",
    ) &&
    !transportWithOptions
  )
    return false
  const root = process.cwd()
  const metadata = path.join(root, ".groot-generated.json")
  if (!fs.existsSync(metadata))
    throw new Error("not a Groot TypeScript project")
  generated = JSON.parse(fs.readFileSync(metadata, "utf8")) as Record<
    string,
    string
  >
  const safe = (target: string) => {
    let current = root
    for (const part of path.relative(root, target).split(path.sep)) {
      current = path.join(current, part)
      if (fs.existsSync(current) && fs.lstatSync(current).isSymbolicLink())
        throw new Error(`symbolic link in target: ${current}`)
    }
  }
  const modules = path.join(root, "src/modules")
  if (transportWithOptions) {
    const parts = (value ?? "").split("/")
    if (parts.length !== 2 || !parts.every((part) => slug.test(part)))
      throw new Error("expected FEATURE/NAME")
    const [feature, name] = parts as [string, string]
    const requested: string[] = []
    let controller: string | undefined, method: string | undefined, routePath: string | undefined, toolName: string | undefined
    for (let i = 0; i < args.length; i += 2) {
      if (!args[i + 1]) throw new Error("missing option value")
      if (args[i] === "--uses") requested.push(...args[i + 1]!.split(","))
      else if (args[i] === "--controller" && !controller)
        controller = args[i + 1]
      else if (args[i] === "--method" && kind === "http" && !method) method = args[i + 1]
      else if (args[i] === "--path" && kind === "http" && !routePath) routePath = args[i + 1]
      else if (args[i] === "--name" && kind === "mcp" && !toolName) toolName = args[i + 1]
      else throw new Error("unknown transport option")
    }
    if (requested.length === 0) requested.push(pascal(name))
    const single = requested.length === 1
    if (method && !["GET", "POST", "PUT", "PATCH", "DELETE"].includes(method)) throw new Error("invalid HTTP method")
    if (routePath && (["/healthz", "/readyz", "/openapi.json", "/docs", "/mcp"].some(prefix => routePath === prefix || routePath!.startsWith(prefix + "/")) || routePath.length > 512 || !routePath.startsWith("/") || routePath.includes("//") || routePath.split("/").some(part => part === "." || part === ".." || !/^[A-Za-z0-9._~-]*$/.test(part)))) throw new Error("invalid HTTP path")
    if (toolName && !/^[A-Za-z0-9_.-]{1,128}$/.test(toolName)) throw new Error("invalid MCP name")
    if (
      !requested.length ||
      new Set(requested).size !== requested.length ||
      requested.some((p) => !/^[A-Z][A-Za-z0-9_]*$/.test(p)) ||
      (controller && !/^[A-Z][A-Za-z0-9_]*$/.test(controller))
    )
      throw new Error("invalid transport ports or controller")
    const itemsPath = path.join(root, ".groot.json"),
      items = JSON.parse(fs.readFileSync(itemsPath, "utf8")) as Item[]
    if (items.some(x => x.feature === feature && x.name === name && (x.transport === kind || !x.transport && x[kind as "http" | "mcp"]))) throw new Error("operation already exists")
    const portNames = requested.map(symbol => {
      const bindingsFile = path.join(root, ".groot-port-bindings.json")
      const bindings = fs.existsSync(bindingsFile) ? JSON.parse(fs.readFileSync(bindingsFile, "utf8")) as {feature:string;port:string;portFile:string}[] : []
      const item = items.find(x => x.feature === feature && !x.uses && pascal(x.name) === symbol)
      const portName = item?.name ?? bindings.find(b => b.feature === feature && b.port === symbol)?.portFile
      if (!portName || !fs.existsSync(path.join(modules, feature, "ports/inbound", `${portName}.ts`))) throw new Error(`unknown inbound port ${symbol}`)
      return portName
    })
    const target = path.join(
        modules,
        feature,
        "adapters/inbound",
        kind!,
        `${name}.ts`,
      ),
      testFile = path.join(root, "test", `${feature}-${name}-${kind}.test.mjs`)
    safe(target)
    safe(testFile)
    if (controller) {
      const controllerName = controller.replace(
        /[A-Z]/g,
        (ch, index) => (index ? "-" : "") + ch.toLowerCase(),
      )
      const controllerFile = path.join(
        modules,
        feature,
        "adapters/inbound",
        kind!,
        `${controllerName}.controller.ts`,
      )
      safe(controllerFile)
      if (
        fs.existsSync(controllerFile) &&
        !generated[path.relative(root, controllerFile)]
      )
        throw new Error("controller target already exists")
    }
    if (fs.existsSync(target) || fs.existsSync(testFile))
      throw new Error("operation already exists")
    for (const [file, hash] of Object.entries(generated)) {
      const full = path.join(root, file)
      safe(full)
      if (editableModule(file)) continue
      if (
        !fs.existsSync(full) ||
        digest(fs.readFileSync(full, "utf8")) !== hash
      )
        throw new Error(`generated file modified: ${file}`)
    }
    // Only generate an echo invocation when the native port actually has the
    // starter string signature. Other contracts receive an editable typed stub.
    const configFile = ts.findConfigFile(root, ts.sys.fileExists, "tsconfig.json")
    let checker: ts.TypeChecker | undefined, program: ts.Program | undefined
    if (configFile && fs.existsSync(path.join(root, "node_modules/effect"))) {
      const config = ts.readConfigFile(configFile, ts.sys.readFile)
      if (!config.error) {
        const parsed = ts.parseJsonConfigFileContent(config.config, ts.sys, path.dirname(configFile))
        program = ts.createProgram(parsed.fileNames, parsed.options)
        checker = program.getTypeChecker()
      }
    }
    const supportsEcho = requested.every((symbol, i) => {
      const file = path.join(modules, feature, "ports/inbound", `${portNames[i]}.ts`)
      const source = program?.getSourceFile(file)
      const declaration = source?.statements.find(statement => ts.isClassDeclaration(statement) && statement.name?.text === symbol)
      if (source && declaration && ts.isClassDeclaration(declaration) && declaration.name && checker) {
        const classSymbol = checker.getSymbolAtLocation(declaration.name)
        const classType = classSymbol && checker.getTypeOfSymbolAtLocation(classSymbol, declaration)
        const service = classType?.getProperty("Service")
        const shape = service && checker.getTypeOfSymbolAtLocation(service, declaration)
        const execute = shape?.getProperty("execute")
        const signature = execute && checker.getTypeOfSymbolAtLocation(execute, declaration).getCallSignatures()[0]
        if (!signature || signature.parameters.length !== 1) return false
        const argument = checker.getTypeOfSymbolAtLocation(signature.parameters[0]!, declaration)
        return !!(argument.flags & ts.TypeFlags.String) && /^Effect<string(?:,|>)/.test(checker.typeToString(signature.getReturnType()))
      }
      // Fresh scaffolded projects may not have dependencies installed yet.
      return /execute\s*\(\s*\w+\s*:\s*string\s*\)\s*:\s*Effect\.Effect<string\b/.test(fs.readFileSync(file, "utf8"))
    })
    const imports = requested
      .map(
        (symbol, i) =>
          `import type { ${symbol} } from "../../../ports/inbound/${portNames[i]}.js"`,
      )
      .join("\n")
    const params = requested
      .map(
        (symbol, i) => `service${i}: Context.Service.Shape<typeof ${symbol}>`,
      )
      .join(", ")
    const steps = requested.map((_, i) => `  results.push(yield* service${i}.execute(input.value))`).join("\n")
    const metadata = kind === "http" ? { ...(method ? { method } : {}), ...(routePath ? { path: routePath } : {}) } : { ...(toolName ? { toolName } : {}) }
    const metadataSource = Object.keys(metadata).length ? `export const Metadata = ${JSON.stringify(metadata)} as const\n` : ""
    const outputSchema = single ? "{ result: Schema.String }" : "{ results: Schema.Array(Schema.String) }"
    const handlerBody = !supportsEcho ? '  return yield* Effect.fail(new Error("Implement this handler"))' : single ? "  return { result: yield* service0.execute(input.value) }" : `  const results: string[] = []\n${steps}\n  return { results }`
    const expected = single ? `{ result: "example" }` : `{ results: [${requested.map(() => '"example"').join(", ")}] }`
    write(
      target,
      `import * as Context from "effect/Context"\nimport * as Effect from "effect/Effect"\nimport * as Schema from "effect/Schema"\n${imports}\nexport const Input = Schema.Struct({ value: Schema.String })\nexport const Output = Schema.Struct(${outputSchema})\n${metadataSource}export const declaredErrors: readonly string[] = []\nexport function handle(${params}, input: typeof Input.Type): Effect.Effect<typeof Output.Type, unknown> {\n return Effect.gen(function* () {\n${handlerBody}\n })\n}\n`,
    )
    const fakeServices = requested
      .map(() => `{ execute: value => Effect.succeed(value) }`)
      .join(", ")
    write(
      testFile,
      `import { test } from "node:test"\nimport assert from "node:assert/strict"\nimport * as Effect from "effect/Effect"\nimport { handle } from "../dist/modules/${feature}/adapters/inbound/${kind}/${name}.js"\ntest("${feature}/${name} ${kind} handler", async () => {\n ${supportsEcho ? `assert.deepEqual(await Effect.runPromise(handle(${fakeServices}, { value: "example" })), ${expected})` : `await assert.rejects(Effect.runPromise(handle(${requested.map(() => "{}").join(", ")}, { value: "example" })), /Implement this handler/)`}\n})\n`,
    )
    items.push({
      feature,
      name,
      http: kind === "http",
      mcp: kind === "mcp",
      transport: kind as "http" | "mcp",
      uses: requested,
      ...(controller ? { controller } : {}),
    })
    items.sort((a, b) => byOperation(a, b))
    addNativeRegistration(root, items.find(item => item.feature === feature && item.name === name && item.transport === kind)!, kind as "http" | "mcp")
    render(root, items)
    writeTracked(root, itemsPath, JSON.stringify(items, null, 2) + "\n")
  } else if (kind === "module") {
    if (!value || !slug.test(value)) throw new Error("expected module slug")
    const layoutIndex = args.indexOf("--layout")
    const layout = layoutIndex < 0 ? "compact" : args[layoutIndex + 1]
    if (
      (layout !== "compact" && layout !== "split") ||
      (layoutIndex >= 0 && args.length !== 2) ||
      (layoutIndex < 0 && args.length)
    )
      throw new Error("expected --layout compact|split")
    const dir = path.join(modules, value),
      moduleFile = path.join(dir, "module.ts"),
      servicesFile = path.join(dir, "services.ts")
    safe(moduleFile)
    safe(servicesFile)
    if (action === "generate" && fs.existsSync(dir))
      throw new Error(`module already exists: ${value}`)
    if (action === "refactor") {
      const rel = path.relative(root, moduleFile)
      if (
        !generated[rel] ||
        !fs.existsSync(moduleFile) ||
        digest(fs.readFileSync(moduleFile, "utf8")) !== generated[rel]
      )
        throw new Error("module has handwritten changes")
      if (
        fs.existsSync(servicesFile) &&
        (!generated[path.relative(root, servicesFile)] ||
          digest(fs.readFileSync(servicesFile, "utf8")) !==
            generated[path.relative(root, servicesFile)])
      )
        throw new Error("services have handwritten changes")
    }
    let expression = "Groot.services()"
    let imports = `import { Groot } from "@groot/typescript-runtime"`
    if (action === "refactor") {
      const original = fs.readFileSync(moduleFile, "utf8")
      const parsed = ts.createSourceFile(
        moduleFile,
        original,
        ts.ScriptTarget.Latest,
        true,
      )
      let initializer: ts.Expression | undefined
      function find(node: ts.Node) {
        if (
          ts.isPropertyAssignment(node) &&
          ts.isIdentifier(node.name) &&
          node.name.text === "services"
        )
          initializer = node.initializer
        ts.forEachChild(node, find)
      }
      find(parsed)
      if (!initializer) throw new Error("unsupported module declaration")
      let declaration = parsed
      if (ts.isIdentifier(initializer) && initializer.text === "Services") {
        if (!fs.existsSync(servicesFile))
          throw new Error("missing split services")
        const split = ts.createSourceFile(
          servicesFile,
          fs.readFileSync(servicesFile, "utf8"),
          ts.ScriptTarget.Latest,
          true,
        )
        const variable = split.statements
          .filter(ts.isVariableStatement)
          .flatMap((stmt) => [...stmt.declarationList.declarations])
          .find((d) => ts.isIdentifier(d.name) && d.name.text === "Services")
        if (!variable?.initializer)
          throw new Error("unsupported split services")
        initializer = variable.initializer
        declaration = split
      }
      if (
        !ts.isCallExpression(initializer) ||
        !ts.isPropertyAccessExpression(initializer.expression) ||
        initializer.expression.name.text !== "services"
      )
        throw new Error("unsupported services declaration")
      expression = initializer.getText(declaration)
      imports = declaration.statements
        .filter(ts.isImportDeclaration)
        .map((stmt) => stmt.getText(declaration))
        .join("\n")
    }
    if (layout === "compact") {
      generatedWrite(
        root,
        moduleFile,
        `${imports}\nexport const Module = Groot.module({ name: "${value}", services: ${expression} })\n`,
      )
      if (action === "refactor" && fs.existsSync(servicesFile)) {
        fs.unlinkSync(servicesFile)
        delete generated[path.relative(root, servicesFile)]
      }
    } else {
      generatedWrite(
        root,
        servicesFile,
        `${imports}\nexport const Services = ${expression}\n`,
      )
      generatedWrite(
        root,
        moduleFile,
        `import { Groot } from "@groot/typescript-runtime"\nimport { Services } from "./services.js"\nexport const Module = Groot.module({ name: "${value}", services: Services })\n`,
      )
    }
  } else if (kind === "error" || kind === "errors") {
    if (action !== "generate" || !value)
      throw new Error("expected generate error or errors")
    const parts = value.split("/"),
      feature = parts[0]!
    if (
      !slug.test(feature) ||
      (kind === "errors"
        ? parts.length !== 1 || args.length !== 0
        : parts.length !== 2 ||
          !parts[1] ||
          !slug.test(parts[1]) ||
          args.length !== 2 ||
          args[0] !== "--kind" ||
          !["invalid", "unavailable"].includes(args[1]!))
    )
      throw new Error("invalid error declaration")
    if (!fs.existsSync(path.join(modules, feature, "module.ts")))
      throw new Error(`unknown module: ${feature}`)
    const catalog = path.join(modules, feature, "errors.ts"),
      catalogRel = path.relative(root, catalog)
    const manifest = path.join(root, ".groot-errors.json")
    safe(catalog)
    safe(manifest)
    const entries = fs.existsSync(manifest)
      ? (JSON.parse(fs.readFileSync(manifest, "utf8")) as {
          feature: string
          name: string
          kind: string
        }[])
      : []
    if (
      fs.existsSync(catalog) &&
      (!generated[catalogRel] ||
        digest(fs.readFileSync(catalog, "utf8")) !== generated[catalogRel])
    )
      throw new Error("error catalog has handwritten changes")
    if (kind === "errors" && fs.existsSync(catalog))
      throw new Error("error catalog already exists")
    if (kind === "error") {
      const name = parts[1]!,
        target = path.join(modules, feature, "errors", `${name}.ts`)
      safe(target)
      if (
        fs.existsSync(target) ||
        entries.some((e) => e.feature === feature && e.name === name)
      )
        throw new Error("error already exists")
      const symbol = pascal(name)
      write(
        target,
        `import * as Schema from "effect/Schema"\nexport class ${symbol} extends Schema.TaggedError<${symbol}>()("${symbol}", {}) {}\n`,
      )
      entries.push({ feature, name, kind: args[1]! })
    }
    const definitions = entries
      .filter((e) => e.feature === feature)
      .map(
        (e) =>
          `  { tag: "${pascal(e.name)}", code: "${feature}.${e.name.replaceAll("-", "_")}", category: "${e.kind}", message: "${pascal(e.name)}", status: ${e.kind === "invalid" ? 400 : 503} }`,
      )
      .join(",\n")
    generatedWrite(
      root,
      catalog,
      `import { Fault } from "@groot/typescript-runtime"\nexport const Errors = Fault.catalog([\n${definitions}\n])\n`,
    )
    writeTracked(root, manifest, JSON.stringify(entries, null, 2) + "\n")
  } else if (kind === "adapter") {
    if (action !== "generate" || value !== "outbound" || !args[0])
      throw new Error("expected generate adapter outbound FEATURE/NAME")
    const parts = args[0].split("/")
    if (parts.length !== 2 || !parts.every((p) => slug.test(p)))
      throw new Error("invalid adapter name")
    const [feature, name] = parts as [string, string]
    let implemented: string[] = [],
      familyName: string | undefined,
      isDefault = false,
      bind = false, driver: "postgres" | undefined
    for (let i = 1; i < args.length; i++) {
      const flag = args[i]
      if (flag === "--default") isDefault = true
      else if (flag === "--bind") bind = true
      else if (flag === "--driver" && !driver && args[i + 1] === "postgres") { driver = "postgres"; i++ }
      else if (flag === "--implements" && args[i + 1])
        implemented.push(...args[++i]!.split(","))
      else if (flag === "--family" && args[i + 1] && !familyName)
        familyName = args[++i]
      else throw new Error("invalid adapter option")
    }
    if (
      (familyName && !slug.test(familyName)) ||
      (isDefault && !familyName) ||
      (!familyName && implemented.length !== 1) ||
      new Set(implemented).size !== implemented.length ||
      implemented.some((p) => !/^[A-Z][A-Za-z0-9_]*$/.test(p))
    )
      throw new Error("invalid adapter declaration")
    const portsDir = path.join(modules, feature, "ports/outbound")
    const available = fs.existsSync(portsDir)
      ? fs.readdirSync(portsDir).filter((f) => f.endsWith(".ts"))
      : []
    const familyPath = path.join(root, ".groot-families.json")
    const families = fs.existsSync(familyPath)
      ? (JSON.parse(fs.readFileSync(familyPath, "utf8")) as Family[])
      : []
    let family = families.find(
      (f) => f.feature === feature && f.name === familyName,
    )
    if (familyName && family && !implemented.length)
      implemented = family.ports.map((p) => p.symbol)
    if (!implemented.length)
      throw new Error("family requires implemented ports")
    const ports = implemented.map((symbol) => {
      const file = available.find((f) => pascal(f.slice(0, -3)) === symbol)
      if (!file) throw new Error(`unknown outbound port ${symbol}`)
      return { symbol, file: file.slice(0, -3) }
    })
    if (family && JSON.stringify(family.ports) !== JSON.stringify(ports))
      throw new Error("family port mismatch")
    const target = path.join(
      modules,
      feature,
      "adapters/outbound",
      `${name}.ts`,
    )
    safe(target)
    if (fs.existsSync(target)) throw new Error("adapter already exists")
    const manifest = path.join(root, ".groot-adapters.json"),
      adapters = fs.existsSync(manifest)
        ? (JSON.parse(fs.readFileSync(manifest, "utf8")) as {
            feature: string
            name: string
            port: string
            portFile: string
          }[])
        : []
    if (
      !familyName &&
      adapters.some((a) => a.feature === feature && a.port === ports[0]!.symbol)
    )
      throw new Error("outbound port already bound")
    if (family?.candidates.includes(name))
      throw new Error("family candidate already exists")
    for (const [file, hash] of Object.entries(generated)) {
      const full = path.join(root, file)
      safe(full)
      if (editableModule(file)) continue
      if (
        !fs.existsSync(full) ||
        digest(fs.readFileSync(full, "utf8")) !== hash
      )
        throw new Error(`generated file modified: ${file}`)
    }
    const items = JSON.parse(
      fs.readFileSync(path.join(root, ".groot.json"), "utf8"),
    ) as Item[]
    const store = ports.every(port => fs.readFileSync(path.join(portsDir, port.file + ".ts"), "utf8").includes(storeMethods))
    const postgres = driver === "postgres" ? postgresAdapter(feature, name, store) : undefined
    const configTarget = path.join(modules, feature, "families", `adapter-${name}-postgres-config.ts`)
    const migration = postgres?.migration && path.join(path.dirname(target), name, postgres.migration.name)
    if (postgres) {
      safe(configTarget)
      if (fs.existsSync(configTarget)) throw new Error("PostgreSQL configuration already exists")
      if (migration) {
        safe(migration)
        if (fs.existsSync(migration)) throw new Error("PostgreSQL migration already exists")
      }
      const pinnedLibrary = path.join(root, ".groot/runtime/typescript/storage")
      const library = fs.existsSync(path.join(pinnedLibrary, "package.json")) ? pinnedLibrary : path.resolve(runtime, "../typescript-storage")
      if (!fs.existsSync(path.join(library, "dist/index.js")) && library !== pinnedLibrary) {
        const build = spawnSync("npm", ["run", "build"], { cwd: library, encoding: "utf8" })
        if (build.error || build.status !== 0) throw new Error("Build the framework TypeScript storage package before generating a PostgreSQL adapter")
      }
      if (!fs.existsSync(path.join(library, "dist/index.js"))) throw new Error("The pinned toolkit is missing the built TypeScript storage package")
      const dependencies = path.join(root, "node_modules")
      if (fs.existsSync(dependencies) && fs.lstatSync(dependencies).isSymbolicLink())
        throw new Error("PostgreSQL dependency installation requires a local node_modules directory")
      const dependency = "@groot/typescript-storage"
      const relative = path.relative(root, library).split(path.sep).join("/")
      const dependencyPath = relative.startsWith("../") ? relative : "./" + relative
      const packagePath = path.join(root, "package.json")
      safe(packagePath)
      const metadata = JSON.parse(fs.readFileSync(packagePath, "utf8")) as { dependencies?: Record<string, string> }
      const declared = metadata.dependencies?.[dependency]
      if (declared && (!declared.startsWith("file:") || path.resolve(root, declared.slice(5)) !== library))
        throw new Error(`Existing ${dependency} dependency does not point to this project toolkit`)
      if (!declared || !fs.existsSync(path.join(dependencies, dependency, "dist/index.js"))) {
        // npm --save normalizes away the ./ prefix. On legacy starters whose
        // .npmrc packs file dependencies, npm ci would then install a copy
        // despite recording a link in the lock. Preserve the manifest spelling.
        metadata.dependencies = { ...metadata.dependencies, [dependency]: "file:" + dependencyPath }
        write(packagePath, JSON.stringify(metadata, null, 2) + "\n")
        const linkMode = library === pinnedLibrary ? "--no-install-links" : "--install-links"
        const install = spawnSync("npm", ["install", linkMode, "--ignore-scripts", "--no-audit", "--no-fund"], { cwd: root, encoding: "utf8" })
        if (install.error || install.status !== 0) throw new Error(`Install ${dependency} failed`)
      }
    }
    if (familyName) {
      if (!family) {
        family = {
          feature,
          name: familyName,
          ports,
          candidates: [],
          default: name,
        }
        families.push(family)
      }
      family.candidates.push(name)
      if (isDefault) family.default = name
      const config = path.join(
        modules,
        feature,
        "families",
        `${familyName}-config.ts`,
      )
      safe(config)
      if (fs.existsSync(config) && !generated[path.relative(root, config)])
        throw new Error("family configuration already exists")
      const field = `${familyName.replaceAll("-", "_")}Provider`,
        prefix = feature.replaceAll("-", "_"),
        key = `${familyName.replaceAll("-", "_")}.provider`
      generatedWrite(
        root,
        config,
        `import { Config } from "@groot/typescript-runtime"\nexport const Settings = Config.group("${prefix}", { ${field}: Config.provider("${key}", { values: [${family.candidates.map((x) => `"${x}"`).join(", ")}], default: "${family.default}" }) })\n`,
      )
      writeTracked(root, familyPath, JSON.stringify(families, null, 2) + "\n")
    } else if (bind) {
      adapters.push({ feature, name, port: ports[0]!.symbol, portFile: ports[0]!.file })
      writeTracked(root, manifest, JSON.stringify(adapters, null, 2) + "\n")
    }
    const acquisition = postgres?.acquisition ?? (name === "memory"
      ? store ? memoryStore : "Effect.succeed({})"
      : `Effect.fail(new Error("Configure the ${name} adapter before use"))`)
    const settingsReason = familyName
      ? `, { required: true, when: { key: "${feature.replaceAll("-", "_")}.${familyName.replaceAll("-", "_")}.provider", equals: "${name}" } }`
      : ""
    if (postgres) {
      writeTracked(root, configTarget, `import { Config } from "@groot/typescript-runtime"\nexport const Settings = Config.group("${feature.replaceAll("-", "_")}", { ${pascal(feature)}${pascal(name)}DSN: Config.secret("${name.replaceAll("-", "_")}.dsn"${settingsReason}) })\n`)
      if (migration && postgres.migration) write(migration, postgres.migration.sql)
    }
    const signature = postgres ? "" : `: Effect.Effect<${ports.map(p => `Context.Service.Shape<typeof ${p.symbol}>`).join(" & ")}, Error>`
    write(
      target,
      `import * as Effect from "effect/Effect"\n${postgres?.imports ?? ""}import type * as Context from "effect/Context"\n${ports.map(p => `import type { ${p.symbol} } from "../../ports/outbound/${p.file}.js"`).join("\n")}\nexport const ${pascal(name)}${signature} = ${acquisition}${postgres ? ` satisfies Effect.Effect<${ports.map(p => `Context.Service.Shape<typeof ${p.symbol}>`).join(" & ")}, unknown, unknown>` : ""}\n`,
    )
    render(root, items)
  } else if (kind === "config") {
    if (action !== "generate" || !value || !slug.test(value) || args.length)
      throw new Error("expected generate config FEATURE")
    const moduleFile = path.join(modules, value, "module.ts"),
      target = path.join(modules, value, "config.ts")
    safe(target)
    if (!fs.existsSync(moduleFile)) throw new Error(`unknown module: ${value}`)
    if (fs.existsSync(target)) throw new Error("configuration already exists")
    write(
      target,
      `import { Config } from "@groot/typescript-runtime"\nexport const Settings = Config.group("${value.replaceAll("-", "_")}", {})\n`,
    )
  } else {
    if (
      action !== "generate" ||
      (value !== "inbound" && value !== "outbound") ||
      !(args.length === 1 || value === "inbound" && args.length === 3 && args[1] === "--implementation" && /^[A-Z][A-Za-z0-9_]*$/.test(args[2] ?? ""))
    )
      throw new Error("expected generate port inbound|outbound FEATURE/NAME [--implementation SYMBOL]")
    const parts = args[0]!.split("/")
    if (
      parts.length !== 2 ||
      !parts[0] ||
      !parts[1] ||
      !parts.every((p) => slug.test(p))
    )
      throw new Error("expected FEATURE/NAME")
    const [feature, name] = parts as [string, string],
      target = path.join(modules, feature, "ports", value, `${name}.ts`)
    safe(target)
    if (!fs.existsSync(path.join(modules, feature, "module.ts")))
      throw new Error(`unknown module: ${feature}`)
    if (fs.existsSync(target)) throw new Error("port already exists")
    const symbol = pascal(name)
    let binding: {feature:string; port:string; portFile:string; implementation:string; implementationFile:string} | undefined
    if (args.length === 3) {
      const requested = args[2]!, appDir = path.join(modules, feature, "app")
      const files = fs.existsSync(appDir) ? fs.readdirSync(appDir).filter(file => file.endsWith(".ts")) : []
      let implementation = requested
      let match = files.find(file => new RegExp(`\\b(?:const|function|class)\\s+${implementation}\\b`).test(fs.readFileSync(path.join(appDir, file), "utf8")))
      if (!match) { implementation = `${requested}Service`; match = files.find(file => new RegExp(`\\b(?:const|function|class)\\s+${implementation}\\b`).test(fs.readFileSync(path.join(appDir, file), "utf8"))) }
      if (!match) throw new Error(`unknown implementation ${requested}`)
      binding = { feature, port: symbol, portFile: name, implementation, implementationFile: match.slice(0,-3) }
      for (const [file, hash] of Object.entries(generated)) { const full = path.join(root, file); safe(full); if (!fs.existsSync(full) || digest(fs.readFileSync(full, "utf8")) !== hash) throw new Error(`generated file modified: ${file}`) }
    }
    const serviceItems = JSON.parse(fs.readFileSync(path.join(root, ".groot.json"), "utf8")) as Item[]
    const boundService = binding && serviceItems.find(item => item.feature === feature && !item.uses && `${pascal(item.name)}Service` === binding!.implementation)
    const shape = boundService ? `Context.Service.Shape<typeof ${pascal(boundService.name)}>` : value === "outbound" ? storeMethods : "{}"
    const typeImport = boundService ? `import type { ${pascal(boundService.name)} } from "./${boundService.name}.js"\n` : value === "outbound" ? 'import type * as Effect from "effect/Effect"\n' : ""
    write(target, `import * as Context from "effect/Context"\n${typeImport}export class ${symbol} extends Context.Service<${symbol}, ${shape}>()("${feature}/${symbol}") {}\n`)
    if (binding) {
      const bindingFile = path.join(root, ".groot-port-bindings.json")
      const list = fs.existsSync(bindingFile) ? JSON.parse(fs.readFileSync(bindingFile, "utf8")) as typeof binding[] : []
      list.push(binding); writeTracked(root, bindingFile, JSON.stringify(list, null, 2) + "\n")
      render(root, JSON.parse(fs.readFileSync(path.join(root, ".groot.json"), "utf8")) as Item[])
    }
  }
  if (kind === "module" && action === "generate" && value) applicationModules(root, [value], true)
  write(metadata, JSON.stringify(generated, null, 2) + "\n")
  return true
}
function main() {
  const [action, kind, value, ...extra] = process.argv.slice(2)
  if (extra.length && action === "generate" && kind === "service") {
    if (extra.length !== 2 || extra[0] !== "--requires" || !value) throw new Error("invalid service requirements")
    const parts = value.split("/")
    if (parts.length !== 2 || !parts.every(part => slug.test(part))) throw new Error("expected FEATURE/NAME")
    const [feature, name] = parts as [string, string]
    const requested = extra[1]!.split(",")
    if (!requested.length || new Set(requested).size !== requested.length || requested.some(symbol => !/^[A-Z][A-Za-z0-9_]*$/.test(symbol))) throw new Error("invalid service requirements")
    const directory = path.join(process.cwd(), "src/modules", feature, "ports/outbound")
    const files = fs.existsSync(directory) ? fs.readdirSync(directory).filter(file => file.endsWith(".ts")) : []
    const ports = requested.map(symbol => {
      const file = files.find(file => new RegExp(`\\b(?:class|const)\\s+${symbol}\\b`).test(fs.readFileSync(path.join(directory, file), "utf8")))
      if (!file) throw new Error(`unknown outbound port ${symbol}`)
      return { symbol, file: file.slice(0, -3) }
    })
    serviceRequirements = { feature, name, ports }
  } else if (extra.length) throw new Error("unsupported generator options")
  if (action === "new") {
    if (value && value !== "--pinned") throw new Error("unsupported new option")
    const name = kind
    if (!name || !slug.test(name))
      throw new Error("project name must be a lowercase slug")
    const root = path.resolve(name)
    if (fs.existsSync(root)) throw new Error(`path already exists: ${name}`)
    const relative = path.relative(root, runtime).split(path.sep).join("/")
    write(
      path.join(root, "package.json"),
      JSON.stringify(
        {
          name,
          version: "0.1.0",
          private: true,
          type: "module",
          groot: { language: "typescript" },
          scripts: {
            typecheck: "tsc --noEmit",
            build: "tsc",
            start: "node dist/index.js",
            test: "npm run build && node --test",
          },
          dependencies: {
            "@groot/typescript-runtime": `file:${relative.startsWith(".") ? relative : "./" + relative}`,
            effect: "4.2.2",
          },
          devDependencies: { typescript: "6.0.3", "@types/node": "24.19.5" },
        },
        null,
        2,
      ) + "\n",
    )
    write(
      path.join(root, "tsconfig.json"),
      JSON.stringify(
        {
          compilerOptions: {
            target: "ES2023",
            module: "NodeNext",
            strict: true,
            outDir: "dist",
            rootDir: "src",
            skipLibCheck: true,
            types: ["node"],
          },
          include: ["src"],
        },
        null,
        2,
      ) + "\n",
    )
    write(path.join(root, "src/bootstrap/transports.ts"), `import { Groot, Http, Mcp } from "@groot/typescript-runtime"\nexport const Transports = Groot.transports(Http.transport([]), Mcp.transport([]))\n`)
    write(path.join(root, "src/bootstrap/application.ts"), `import { Groot } from "@groot/typescript-runtime"\nimport { Transports } from "./transports.js"\nexport const Application = Groot.application({ name: "${name}", modules: [], transports: Transports })\n`)
    writeTracked(root, path.join(root, ".groot.json"), "[]\n")
    write(path.join(root, ".gitignore"), "node_modules/\ndist/\n.env\n")
    write(path.join(root, ".npmrc"), value === "--pinned" ? "install-links=false\n" : "install-links=true\n")
    render(root, [])
    write(
      path.join(root, ".groot-generated.json"),
      JSON.stringify(generated, null, 2) + "\n",
    )
  } else if (
    action === "generate" ||
    action === "wire" ||
    action === "check-wire"
  ) {
    if (action === "generate") {
      if (!kind || !["service", "http", "mcp"].includes(kind) || !value)
        throw new Error("usage: generate service|http|mcp FEATURE/NAME")
      const [feature, name, extra] = value.split("/")
      if (
        !feature ||
        !name ||
        extra !== undefined ||
        !slug.test(feature) ||
        !slug.test(name)
      )
        throw new Error("expected FEATURE/NAME using lowercase slugs")
    }
    const root = process.cwd(),
      metadata = path.join(root, ".groot.json")
    let items = JSON.parse(fs.readFileSync(metadata, "utf8")) as Item[]
    if (
      !Array.isArray(items) ||
      items.some(
        (x) =>
          !x ||
          typeof x.feature !== "string" ||
          !slug.test(x.feature) ||
          typeof x.name !== "string" ||
          !slug.test(x.name) ||
          typeof x.http !== "boolean" ||
          typeof x.mcp !== "boolean",
      )
    )
      throw new Error("invalid Groot metadata")
    const manifest = path.join(root, ".groot-generated.json")
    generated = JSON.parse(fs.readFileSync(manifest, "utf8")) as Record<
      string,
      string
    >
    for (const [file, hash] of Object.entries(generated)) {
      if (editableModule(file)) continue
      if (
        (action === "wire" || action === "check-wire") &&
        file !== "src/index.ts" && file !== "src/bootstrap/composition.generated.ts" &&
        file !== "src/settings.ts" && !file.startsWith(".groot")
      )
        continue
      const target = path.resolve(root, file)
      if (
        !target.startsWith(root + path.sep) ||
        !fs.existsSync(target) ||
        digest(fs.readFileSync(target, "utf8")) !== hash
      )
        throw new Error(`generated file modified: ${file}`)
    }
    if (action !== "generate") items = reconcileNative(root, items)
    if (action === "generate") {
      const [feature, name] = value!.split("/") as [string, string]
      const normalized = (x: Item) =>
        `${x.feature}_${x.name}`.replaceAll("-", "_")
      if (
        items.some(
          (x) =>
            normalized(x) ===
              normalized({ feature, name, http: false, mcp: false }) &&
            (x.feature !== feature || x.name !== name),
        )
      )
        throw new Error("operation name collision")
      const symbols = items
        .filter((x) => x.feature === feature && x.name !== name)
        .flatMap((x) => [pascal(x.name), `${pascal(x.name)}Service`])
      if (
        ["Groot", "Module", ...symbols].some(
          (x) => x === pascal(name) || x === `${pascal(name)}Service`,
        )
      )
        throw new Error("service symbol collision")
      let item = items.find((x) => x.feature === feature && x.name === name)
      if (!item) {
        item = { feature, name, http: false, mcp: false }
        items.push(item)
      } else if (kind === "service" || item[kind as "http" | "mcp"])
        throw new Error(`already exists: ${kind} ${value}`)
      if (kind === "http" || kind === "mcp") { item[kind] = true; addNativeRegistration(root, item, kind) }
    }
    items.sort((a, b) =>
      `${a.feature}/${a.name}`.localeCompare(`${b.feature}/${b.name}`),
    )
    const targets = [
      path.join(root, fs.existsSync(path.join(root, "src/bootstrap/application.ts")) ? "src/bootstrap/composition.generated.ts" : "src/index.ts"),
      path.join(root, "src/settings.ts"),
      ...new Set(
        items.map((x) =>
          path.join(root, "src/modules", x.feature, "module.ts"),
        ),
      ),
      ...items.flatMap((x) => [
        path.join(root, "test", `${x.feature}-${x.name}.test.mjs`),
        path.join(root, "src/modules", x.feature, "app", `${x.name}.ts`),
        path.join(
          root,
          "src/modules",
          x.feature,
          "ports/inbound",
          `${x.name}.ts`,
        ),
      ]),
    ]
    for (const target of targets) {
      let current = root
      for (const part of path.relative(root, target).split(path.sep)) {
        current = path.join(current, part)
        if (fs.existsSync(current) && fs.lstatSync(current).isSymbolicLink())
          throw new Error(`symbolic link in target: ${current}`)
      }
      const rel = path.relative(root, target)
      if (
        (rel === "src/index.ts" || rel === "src/bootstrap/composition.generated.ts" ||
          rel === "src/settings.ts") &&
        fs.existsSync(target) &&
        !generated[rel]
      )
        throw new Error(`untracked generated target: ${rel}`)
    }
    checkingWire = action === "check-wire"
    if (action === "wire") {
      const artifacts = ["src/index.ts", "src/bootstrap/composition.generated.ts", "src/settings.ts"]
      const originals = new Map(artifacts.map(rel => {
        const target = path.join(root, rel)
        return [target, fs.existsSync(target) ? fs.readFileSync(target) : undefined] as const
      }))
      try {
        // Prepare against the current settings and generated host before validating.
        render(root, items, true, true)
        validatingWire = true
        render(root, items, true)
      } catch (error) {
        for (const [target, original] of originals) {
          if (original === undefined) fs.rmSync(target, { force: true })
          else fs.writeFileSync(target, original)
        }
        throw error
      }
    } else render(root, items, action !== "generate")
    if (checkingWire) return
    writeTracked(root, metadata, JSON.stringify(items, null, 2) + "\n")
    write(manifest, JSON.stringify(generated, null, 2) + "\n")
  } else
    throw new Error(
      "usage: scaffold.ts new NAME | generate service|http|mcp FEATURE/NAME",
    )
}
try {
  if (!special()) main()
} catch (error) {
  console.error(error instanceof Error ? error.message : error)
  process.exitCode = 1
}
