import * as fs from "node:fs"
import { createHash } from "node:crypto"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import ts from "typescript"

type Item = { feature: string; name: string; http: boolean; mcp: boolean }
const runtime = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../../../runtimes/typescript",
)
const slug = /^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/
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
    if (!fs.existsSync(file) || fs.readFileSync(file, "utf8") !== content) throw new Error(`stale wiring: ${path.relative(root, file)}; run groot wire`)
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

  const features = [...new Set(items.map((x) => x.feature))].sort()
  if (!wiringOnly)
    for (const feature of features) {
      const services = items.filter((x) => x.feature === feature)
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
      const imports = services
        .map(
          (x) =>
            `import { ${pascal(x.name)}Service } from "./app/${x.name}.js"\nimport { ${pascal(x.name)} } from "./ports/inbound/${x.name}.js"`,
        )
        .join("\n")
      const declarations = services
        .map(
          (x) =>
            `    Groot.provide(${pascal(x.name)}Service).as(${pascal(x.name)})`,
        )
        .join(",\n")
      generatedWrite(
        root,
        path.join(dir, "module.ts"),
        `import { Groot } from "@groot/typescript-runtime"\n${imports}\nexport const Module = Groot.module({ name: "${feature}", services: Groot.services(\n${declarations}\n  ) })\n`,
      )
    }
  const imports = items
    .map(
      (x, i) =>
        `import { ${pascal(x.name)} as Port${i} } from "./modules/${x.feature}/ports/inbound/${x.name}.js"`,
    )
    .join("\n")
  const moduleImports = features
    .map(
      (x, i) =>
        `import { Module as Module${i} } from "./modules/${x}/module.js"`,
    )
    .join("\n")
  const layers = features.map((_, i) => `Module${i}`).join(", ")

  const entries = items
    .map(
      (x, i) =>
        `  { feature: "${x.feature}", name: "${x.name}", http: ${x.http} && options.http, mcp: ${x.mcp} && options.mcp, execute: (value: string) => Effect.flatMap(store.service.snapshot, snapshot => Effect.provide(Effect.flatMap(Port${i}, service => service.execute(value)), Context.add(context, Settings, { ...store.service, snapshot: Effect.succeed(snapshot) }))) }`,
    )
    .join(",\n")
  generatedWrite(
    root,
    path.join(root, "src/index.ts"),
    `import * as Effect from "effect/Effect"\nimport * as Layer from "effect/Layer"\nimport * as Context from "effect/Context"\nimport { Config, Groot, run, startupOptions } from "@groot/typescript-runtime"\nimport { Schema, Settings } from "./settings.js"\n${imports}\n${moduleImports}\nrun(Effect.gen(function* () {\n  const options = yield* Effect.sync(() => startupOptions())\n  const store = yield* Config.make(Schema, { directory: options.configDirectory, strict: true })\n  yield* Config.watch(store, 1000)\n  ${items.length ? `const graph = Groot.layer(${layers})\n  const context = yield* Layer.build(Layer.provide(graph, Layer.succeed(Settings, store.service)))\n  return { operations: [\n${entries}\n  ], http: options.http, mcp: options.mcp }` : "return { operations: [], http: options.http, mcp: options.mcp }"}\n}))\n`,
  )
}
function main() {
  const [action, kind, value] = process.argv.slice(2)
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
  } else if (action === "generate" || action === "wire" || action === "check-wire") {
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
  main()
} catch (error) {
  console.error(error instanceof Error ? error.message : error)
  process.exitCode = 1
}
