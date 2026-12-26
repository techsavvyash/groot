import * as fs from "node:fs"
import { createHash } from "node:crypto"
import * as path from "node:path"
import { fileURLToPath } from "node:url"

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
function generatedWrite(root: string, file: string, content: string) {
  write(file, content)
  generated[path.relative(root, file)] = digest(content)
}
function render(root: string, items: Item[]) {
  const features = [...new Set(items.map((x) => x.feature))].sort()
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
        `  { feature: "${x.feature}", name: "${x.name}", http: ${x.http}, mcp: ${x.mcp}, execute: (value: string) => Effect.provide(Effect.flatMap(Port${i}, service => service.execute(value)), context) }`,
    )
    .join(",\n")
  generatedWrite(
    root,
    path.join(root, "src/index.ts"),
    `import * as Effect from "effect/Effect"\nimport * as Layer from "effect/Layer"\nimport { Groot, run } from "@groot/typescript-runtime"\n${imports}\n${moduleImports}\n${items.length ? `const graph = Groot.layer(${layers})\nrun(Effect.map(Layer.build(graph), context => [\n${entries}\n]))` : "run([])"}\n`,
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
            test: "node --test",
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
  } else if (action === "generate") {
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
      const target = path.resolve(root, file)
      if (
        !target.startsWith(root + path.sep) ||
        !fs.existsSync(target) ||
        digest(fs.readFileSync(target, "utf8")) !== hash
      )
        throw new Error(`generated file modified: ${file}`)
    }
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
    items.sort((a, b) =>
      `${a.feature}/${a.name}`.localeCompare(`${b.feature}/${b.name}`),
    )
    const targets = [
      path.join(root, "src/index.ts"),
      ...new Set(
        items.map((x) =>
          path.join(root, "src/modules", x.feature, "module.ts"),
        ),
      ),
      ...items.flatMap((x) => [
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
        (rel === "src/index.ts" || rel.endsWith("/module.ts")) &&
        fs.existsSync(target) &&
        !generated[rel]
      )
        throw new Error(`untracked generated target: ${rel}`)
    }
    render(root, items)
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
