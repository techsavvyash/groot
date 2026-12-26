import * as fs from "node:fs"
import { createHash } from "node:crypto"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import ts from "typescript"
import { model } from "./model-cli.ts"

type Item = {
  feature: string
  name: string
  http: boolean
  mcp: boolean
  uses?: string[]
  controller?: string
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
let checkingWire = false
function generatedWrite(root: string, file: string, content: string) {
  if (checkingWire) {
    if (!fs.existsSync(file) || fs.readFileSync(file, "utf8") !== content)
      throw new Error(
        `stale wiring: ${path.relative(root, file)}; run groot wire`,
      )
  } else write(file, content)
  generated[path.relative(root, file)] = digest(content)
}
function render(root: string, items: Item[], wiringOnly = false) {
  const moduleDir = path.join(root, "src/modules")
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
  }
  const configImports = configs
    .map(
      (feature, i) =>
        `import { Settings as Group${i} } from "./modules/${feature}/config.js"`,
    )
    .join("\n")
  const schema = configs.length
    ? `Config.combine(${configs.map((_, i) => `Group${i}`).join(", ")})`
    : `Config.group("app", {})`
  generatedWrite(
    root,
    path.join(root, "src/settings.ts"),
    `import * as Context from "effect/Context"\nimport { Config } from "@groot/typescript-runtime"\n${configImports}\nexport const Schema = ${schema}\nexport class Settings extends Context.Service<Settings, Config.ConfigService<typeof Schema.fields>>()("Settings") {}\n`,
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
  const features = [
    ...new Set([
      ...items.map((x) => x.feature),
      ...adapters.map((a) => a.feature),
    ]),
  ].sort()
  if (!wiringOnly)
    for (const feature of features) {
      const services = items.filter((x) => x.feature === feature && !x.uses)
      const dir = path.join(root, "src/modules", feature)
      for (const item of services) {
        const symbol = pascal(item.name)
        write(
          path.join(dir, "app", `${item.name}.ts`),
          `import * as Effect from "effect/Effect"\nexport const ${symbol}Service = Effect.succeed({ execute: (value: string) => Effect.succeed(value) })\n`,
          false,
        )
        write(
          path.join(root, "test", `${feature}-${item.name}.test.mjs`),
          `import { test } from "node:test"\nimport assert from "node:assert/strict"\nimport * as Effect from "effect/Effect"\nimport { ${symbol}Service } from "../dist/modules/${feature}/app/${item.name}.js"\ntest("${feature}/${item.name} operation", async () => {\n  const result = await Effect.runPromise(Effect.flatMap(${symbol}Service, service => service.execute("example")))\n  assert.equal(result, "example")\n})\n`,
          false,
        )
        write(
          path.join(dir, "ports", "inbound", `${item.name}.ts`),
          `import * as Context from "effect/Context"\nimport type * as Effect from "effect/Effect"\nexport class ${symbol} extends Context.Service<${symbol}, { execute(value: string): Effect.Effect<string, unknown> }>()("${feature}/${symbol}") {}\n`,
          false,
        )
      }
      const featureAdapters = adapters.filter((a) => a.feature === feature)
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
          .join("")
      const declarations = services
        .map(
          (x) =>
            `    Groot.provide(${pascal(x.name)}Service).as(${pascal(x.name)})`,
        )
        .concat(
          featureAdapters.map(
            (a) => `    Groot.provide(${pascal(a.name)}).as(${a.port})`,
          ),
        )
        .join(",\n")
      const moduleFile = path.join(dir, "module.ts"),
        servicesFile = path.join(dir, "services.ts")
      if (
        fs.existsSync(servicesFile) &&
        generated[path.relative(root, servicesFile)]
      ) {
        generatedWrite(
          root,
          servicesFile,
          `import { Groot } from "@groot/typescript-runtime"\n${imports}\nexport const Services = Groot.services(\n${declarations}\n)\n`,
        )
        generatedWrite(
          root,
          moduleFile,
          `import { Groot } from "@groot/typescript-runtime"\nimport { Services } from "./services.js"\nexport const Module = Groot.module({ name: "${feature}", services: Services })\n`,
        )
      } else
        generatedWrite(
          root,
          moduleFile,
          `import { Groot } from "@groot/typescript-runtime"\n${imports}\nexport const Module = Groot.module({ name: "${feature}", services: Groot.services(\n${declarations}\n  ) })\n`,
        )
    }
  if (!wiringOnly) {
    const groups = new Map<string, Item[]>()
    for (const item of items)
      if (item.uses && item.controller) {
        const transport = item.http ? "http" : "mcp",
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
  const handlers = items
    .flatMap((x, i) => {
      if (!x.uses) return []
      const transport = x.http ? "http" : "mcp"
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
        ? `  Fault.declare(${errorFeatures.includes(item.feature) ? `Errors${pascal(item.feature)}` : "[]"}, Declared${i})`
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
  const layers = features.map((_, i) => `Module${i}`).join(", ")
  let dependencyImports = "", dependencies = "", canPrune = false
  if (items.length) try {
    const project = ts.readConfigFile(path.join(root, "tsconfig.json"), ts.sys.readFile)
    if (!project.error) {
      const config = ts.parseJsonConfigFileContent(project.config, ts.sys, root)
      const program = ts.createProgram(config.fileNames, { ...config.options, noEmit: true })
      if (!config.errors.length && !ts.getPreEmitDiagnostics(program).length) {
        const projection = model(root), imports = new Map<string, string>()
        function alias(portId: string): string {
          const existing = imports.get(portId); if (existing) return existing
          const [feature, direction, symbol] = portId.slice(5).split("/") as [string, string, string]
          const folder = path.join(root, "src/modules", feature, "ports", direction)
          const file = fs.readdirSync(folder).find(name => name.endsWith(".ts") && fs.readFileSync(path.join(folder, name), "utf8").includes(`class ${symbol} `))
          if (!file) throw new Error(`cannot locate dependency port ${portId}`)
          const name = `Dependency${imports.size}`
          imports.set(portId, name)
          dependencyImports += `import { ${symbol} as ${name} } from "./modules/${feature}/ports/${direction}/${file.slice(0,-3)}.js"\n`
          return name
        }
        const rules: string[] = []
        for (const provider of projection.providers) {
          const requirements = projection.requirements.filter(r => r.consumerId === provider.id)
          if (!requirements.length) continue
          const ports = provider.portIds as string[]
          if (!ports.length) throw new Error("provider has no ports")
          rules.push(`{ provider: ${alias(ports[0]!)}, requires: [${requirements.map(r => alias(String(r.portId))).join(", ")}] }`)
        }
        dependencies = rules.join(", ")
        canPrune = true
      }
    }
  } catch { canPrune = false; dependencyImports = ""; dependencies = "" }
  const rootPorts = items.flatMap((x, i) => {
    const tags = (x.uses ?? [pascal(x.name)]).map((_, j) => `Port${i}_${j}`).join(", ")
    return [`...(${x.http} && options.http || ${x.mcp} && options.mcp ? [${tags}] : [])`]
  }).join(", ")
  const graphExpression = canPrune ? `Groot.reachable([${layers}], [${rootPorts}], [${dependencies}])` : `Groot.layer(${layers})`


  const entries = items
    .map((x, i) => {
      const effect = x.uses
        ? `Effect.gen(function* () { ${x.uses.map((_, j) => `const service${j} = yield* Port${i}_${j};`).join(" ")} return yield* Handler${i}(${x.uses.map((_, j) => `service${j}`).join(", ")}, value) })`
        : `Effect.flatMap(Port${i}_0, service => service.execute(value))`
      return `  { feature: "${x.feature}", name: "${x.name}", http: ${x.http} && options.http, mcp: ${x.mcp} && options.mcp, ${x.uses ? `faults: ${errorFeatures.includes(x.feature) ? `Errors${pascal(x.feature)}` : "[]"}, declaredErrors: Declared${i}, ` : ""}execute: (value: string) => Effect.flatMap(store.service.snapshot, snapshot => Effect.provide(${effect}, Context.add(context, Settings, { ...store.service, snapshot: Effect.succeed(snapshot) }))) }`
    })
    .join(",\n")
  generatedWrite(
    root,
    path.join(root, "src/index.ts"),
    `import * as Effect from "effect/Effect"\nimport * as Layer from "effect/Layer"\nimport * as Context from "effect/Context"\nimport { Config, Fault, Groot, run, startupOptions } from "@groot/typescript-runtime"\nimport { Schema, Settings } from "./settings.js"\n${imports}\n${handlers}\n${errorImports}\n${dependencyImports}\n${moduleImports}\nrun(Effect.gen(function* () {\n  const options = yield* Effect.sync(() => startupOptions())\n  const store = yield* Config.make(Schema, { directory: options.configDirectory, strict: true })\n  yield* Config.watch(store, 1000)\n${errorChecks}\n  ${items.length ? `const graph = ${graphExpression}\n  const context = yield* Layer.build(Layer.provide(graph, Layer.succeed(Settings, store.service)))\n  return { operations: [\n${entries}\n  ], http: options.http, mcp: options.mcp }` : "return { operations: [], http: options.http, mcp: options.mcp }"}\n}))\n`,
  )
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
    let controller: string | undefined
    for (let i = 0; i < args.length; i += 2) {
      if (!args[i + 1]) throw new Error("missing option value")
      if (args[i] === "--uses") requested.push(...args[i + 1]!.split(","))
      else if (args[i] === "--controller" && !controller)
        controller = args[i + 1]
      else throw new Error("unknown transport option")
    }
    if (
      !requested.length ||
      new Set(requested).size !== requested.length ||
      requested.some((p) => !/^[A-Z][A-Za-z0-9_]*$/.test(p)) ||
      (controller && !/^[A-Z][A-Za-z0-9_]*$/.test(controller))
    )
      throw new Error("invalid transport ports or controller")
    const itemsPath = path.join(root, ".groot.json"),
      items = JSON.parse(fs.readFileSync(itemsPath, "utf8")) as Item[]
    if (items.some((x) => x.feature === feature && x.name === name))
      throw new Error("operation already exists")
    const portNames = requested.map((symbol) => {
      const item = items.find(
        (x) => x.feature === feature && !x.uses && pascal(x.name) === symbol,
      )
      if (
        !item ||
        !fs.existsSync(
          path.join(modules, feature, "ports/inbound", `${item.name}.ts`),
        )
      )
        throw new Error(`unknown inbound port ${symbol}`)
      return item.name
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
      if (
        !fs.existsSync(full) ||
        digest(fs.readFileSync(full, "utf8")) !== hash
      )
        throw new Error(`generated file modified: ${file}`)
    }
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
    const steps = requested
      .map((_, i) => `  current = yield* service${i}.execute(current)`)
      .join("\n")
    write(
      target,
      `import * as Context from "effect/Context"\nimport * as Effect from "effect/Effect"\n${imports}\nexport const declaredErrors: readonly string[] = []\nexport function handle(${params}, value: string): Effect.Effect<string, unknown> {\n return Effect.gen(function* () {\n  let current = value\n${steps}\n  return current\n })\n}\n`,
    )
    const fakeServices = requested
      .map(() => `{ execute: value => Effect.succeed(value) }`)
      .join(", ")
    write(
      testFile,
      `import { test } from "node:test"\nimport assert from "node:assert/strict"\nimport * as Effect from "effect/Effect"\nimport { handle } from "../dist/modules/${feature}/adapters/inbound/${kind}/${name}.js"\ntest("${feature}/${name} ${kind} handler", async () => {\n assert.equal(await Effect.runPromise(handle(${fakeServices}, "example")), "example")\n})\n`,
    )
    items.push({
      feature,
      name,
      http: kind === "http",
      mcp: kind === "mcp",
      uses: requested,
      ...(controller ? { controller } : {}),
    })
    items.sort((a, b) => byOperation(a, b))
    render(root, items)
    write(itemsPath, JSON.stringify(items, null, 2) + "\n")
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
    write(manifest, JSON.stringify(entries, null, 2) + "\n")
  } else if (kind === "adapter") {
    if (
      action !== "generate" ||
      value !== "outbound" ||
      args.length !== 3 ||
      args[1] !== "--implements"
    )
      throw new Error(
        "expected generate adapter outbound FEATURE/NAME --implements PORT",
      )
    const parts = args[0]!.split("/")
    const port = args[2]!
    if (
      parts.length !== 2 ||
      !parts.every((p) => slug.test(p)) ||
      !/^[A-Z][A-Za-z0-9_]*$/.test(port)
    )
      throw new Error("invalid adapter name or port")
    const [feature, name] = parts as [string, string],
      portsDir = path.join(modules, feature, "ports/outbound")
    const portFile = fs.existsSync(portsDir)
      ? fs
          .readdirSync(portsDir)
          .find(
            (file) =>
              file.endsWith(".ts") && pascal(file.slice(0, -3)) === port,
          )
      : undefined
    if (!portFile) throw new Error(`unknown outbound port ${port}`)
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
    if (adapters.some((a) => a.feature === feature && a.port === port))
      throw new Error("outbound port already bound")
    for (const [file, hash] of Object.entries(generated)) {
      const full = path.join(root, file)
      safe(full)
      if (
        !fs.existsSync(full) ||
        digest(fs.readFileSync(full, "utf8")) !== hash
      )
        throw new Error(`generated file modified: ${file}`)
    }
    const items = JSON.parse(
      fs.readFileSync(path.join(root, ".groot.json"), "utf8"),
    ) as Item[]
    adapters.push({ feature, name, port, portFile: portFile.slice(0, -3) })
    write(
      target,
      `import * as Effect from "effect/Effect"\nexport const ${pascal(name)} = Effect.succeed({})\n`,
    )
    write(manifest, JSON.stringify(adapters, null, 2) + "\n")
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
      `import { Config } from "@groot/typescript-runtime"\nexport const Settings = Config.group("${value}", {})\n`,
    )
  } else {
    if (
      action !== "generate" ||
      (value !== "inbound" && value !== "outbound") ||
      args.length !== 1
    )
      throw new Error("expected generate port inbound|outbound FEATURE/NAME")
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
    write(
      target,
      `import * as Context from "effect/Context"\nexport class ${symbol} extends Context.Service<${symbol}, {}>()("${feature}/${symbol}") {}\n`,
    )
  }
  write(metadata, JSON.stringify(generated, null, 2) + "\n")
  return true
}
function main() {
  const [action, kind, value, ...extra] = process.argv.slice(2)
  if (extra.length) throw new Error("unsupported generator options")
  if (action === "new") {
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
    write(path.join(root, ".groot.json"), "[]\n")
    write(path.join(root, ".gitignore"), "node_modules/\ndist/\n.env\n")
    write(path.join(root, ".npmrc"), "install-links=true\n")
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
    const items = JSON.parse(fs.readFileSync(metadata, "utf8")) as Item[]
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
      if (
        action === "wire" &&
        file !== "src/index.ts" &&
        file !== "src/settings.ts"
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
      if (kind === "http" || kind === "mcp") item[kind] = true
    }
    items.sort((a, b) =>
      `${a.feature}/${a.name}`.localeCompare(`${b.feature}/${b.name}`),
    )
    const targets = [
      path.join(root, "src/index.ts"),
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
        (rel === "src/index.ts" ||
          rel === "src/settings.ts" ||
          (action === "generate" && rel.endsWith("/module.ts"))) &&
        fs.existsSync(target) &&
        !generated[rel]
      )
        throw new Error(`untracked generated target: ${rel}`)
    }
    checkingWire = action === "check-wire"
    render(root, items, action !== "generate")
    if (checkingWire) return
    write(metadata, JSON.stringify(items, null, 2) + "\n")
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
