import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"

export interface Application {
  irVersion: "1.0"
  language: "typescript"
  modules: Module[]
}
export interface Module {
  id: string
  providers: Provider[]
}
export interface Provider {
  id: string
  constructor: string
  scope: "application"
  ports: string[]
  source: { file: string; line: number }
}

/** Inspect explicit declarations without importing or executing application code. */
export function inspect(directory: string, options: { allowAmbiguousPorts?: boolean } = {}): Application {
  const root = path.resolve(directory)
  const files: string[] = []
  function walk(dir: string) {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      if (
        entry.isDirectory() &&
        !["node_modules", "dist", ".git"].includes(entry.name)
      )
        walk(path.join(dir, entry.name))
      else if (entry.isFile() && entry.name === "module.ts")
        files.push(path.join(dir, entry.name))
    }
  }
  walk(root)
  const modules: Module[] = []
  const ids = new Set<string>()
  const add = (id: string) => {
    if (ids.has(id)) throw new Error(`duplicate or ambiguous ID ${id}`)
    ids.add(id)
  }
  for (const file of files.sort()) {
    const source = ts.createSourceFile(
      file,
      fs.readFileSync(file, "utf8"),
      ts.ScriptTarget.Latest,
      true,
    )
    const values = new Map<string, ts.Expression>()
    const imports = new Map<string, string>()
    const scanned = new Set<string>()
    const key = (f: string, n: string) => `${f}#${n}`
    function scan(s: ts.SourceFile) {
      if (scanned.has(s.fileName)) return
      scanned.add(s.fileName)
      for (const statement of s.statements) {
        if (ts.isVariableStatement(statement))
          for (const d of statement.declarationList.declarations)
            if (ts.isIdentifier(d.name) && d.initializer)
              values.set(key(s.fileName, d.name.text), d.initializer)
        if (
          ts.isImportDeclaration(statement) &&
          ts.isStringLiteral(statement.moduleSpecifier)
        ) {
          const bindings = statement.importClause?.namedBindings
          if (bindings && ts.isNamedImports(bindings))
            for (const e of bindings.elements)
              imports.set(
                key(s.fileName, e.name.text),
                statement.moduleSpecifier.text +
                  "#" +
                  (e.propertyName?.text ?? e.name.text),
              )
          if (bindings && ts.isNamespaceImport(bindings))
            imports.set(
              key(s.fileName, bindings.name.text),
              statement.moduleSpecifier.text + "#*",
            )
        }
      }
    }
    scan(source)
    function imported(e: ts.Identifier): string | undefined {
      return imports.get(key(e.getSourceFile().fileName, e.text))
    }
    function isGroot(e: ts.Expression): boolean {
      if (!ts.isIdentifier(e)) return false
      const ref = imported(e)
      return (
        !!ref &&
        ref.endsWith("#Groot") &&
        ref.slice(0, ref.lastIndexOf("#")) === "@groot/typescript-runtime"
      )
    }
    function resolve(e: ts.Expression): ts.Expression {
      const seen = new Set<string>()
      while (true) {
        if (
          ts.isParenthesizedExpression(e) ||
          ts.isAsExpression(e) ||
          ts.isSatisfiesExpression(e)
        ) {
          e = e.expression
          continue
        }
        if (!ts.isIdentifier(e)) break
        const k = key(e.getSourceFile().fileName, e.text)
        if (seen.has(k)) throw new Error(`cyclic declaration ${e.text}`)
        seen.add(k)
        let value = values.get(k)
        const ref = imported(e)
        if (!value && ref?.startsWith(".")) {
          const [specifier, symbol] = ref.split("#") as [string, string]
          const target = path.resolve(
            path.dirname(e.getSourceFile().fileName),
            specifier.replace(/\.(?:js|ts)$/, "") + ".ts",
          )
          if (target.startsWith(root + path.sep) && fs.existsSync(target)) {
            const loaded = ts.createSourceFile(
              target,
              fs.readFileSync(target, "utf8"),
              ts.ScriptTarget.Latest,
              true,
            )
            scan(loaded)
            value = values.get(key(target, symbol))
          }
        }
        if (!value) break
        e = value
      }
      return e
    }
    function call(e: ts.Expression, name: string): ts.CallExpression {
      e = resolve(e)
      if (
        !ts.isCallExpression(e) ||
        !ts.isPropertyAccessExpression(e.expression) ||
        e.expression.name.text !== name ||
        !isGroot(e.expression.expression)
      )
        throw new Error(`${file}: expected static Groot.${name} declaration`)
      return e
    }
    function property(
      o: ts.ObjectLiteralExpression,
      name: string,
    ): ts.Expression {
      const p = o.properties.find(
        (p) =>
          ts.isPropertyAssignment(p) &&
          p.name.getText(source).replace(/^['"]|['"]$/g, "") === name,
      )
      if (!p || !ts.isPropertyAssignment(p))
        throw new Error(`${file}: missing ${name}`)
      return p.initializer
    }
    for (const init of [...values.entries()]
      .filter(([k]) => k.startsWith(file + "#"))
      .map(([, v]) => v)) {
      if (
        !ts.isCallExpression(init) ||
        !ts.isPropertyAccessExpression(init.expression) ||
        init.expression.name.text !== "module" ||
        !isGroot(init.expression.expression)
      )
        continue
      const arg = init.arguments[0] && resolve(init.arguments[0])
      if (!arg || !ts.isObjectLiteralExpression(arg))
        throw new Error(`${file}: expected module object`)
      if (arg.properties.some((p) => !ts.isPropertyAssignment(p)))
        throw new Error(`${file}: module must use explicit properties`)
      const n = resolve(property(arg, "name"))
      if (
        !ts.isStringLiteral(n) ||
        !/^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/.test(n.text)
      )
        throw new Error(`${file}: invalid module name`)
      const name = n.text,
        id = `module:${name}`
      add(id)
      const providers: Provider[] = []
      const serviceCall = call(property(arg, "services"), "services")
      for (const service of serviceCall.arguments) {
        const expr = resolve(service)
        if (ts.isCallExpression(expr) && ts.isPropertyAccessExpression(expr.expression) && expr.expression.name.text === "select") {
          let cursor: ts.Expression = expr
          while (ts.isCallExpression(cursor) && ts.isPropertyAccessExpression(cursor.expression) && cursor.expression.name.text !== "family") cursor = resolve(cursor.expression.expression)
          if (ts.isCallExpression(cursor) && ts.isPropertyAccessExpression(cursor.expression) && cursor.expression.name.text === "family" && isGroot(cursor.expression.expression)) continue
        }
        if (
          !ts.isCallExpression(expr) ||
          !ts.isPropertyAccessExpression(expr.expression) ||
          expr.expression.name.text !== "as" ||
          !expr.arguments.length
        )
          throw new Error(`${file}: expected provider .as(...)`)
        const provide = call(expr.expression.expression, "provide")
        const ctor = provide.arguments[0]
        if (
          !ctor ||
          !ts.isIdentifier(ctor) ||
          !/^[A-Z][A-Za-z0-9_]*$/.test(ctor.text) ||
          provide.arguments.length !== 1
        )
          throw new Error(`${file}: expected named provider`)
        const providerId = `provider:${name}/${ctor.text}`
        add(providerId)
        const ports = expr.arguments
          .map((port) => {
            if (
              !ts.isIdentifier(port) ||
              !/^[A-Z][A-Za-z0-9_]*$/.test(port.text)
            )
              throw new Error(`${file}: expected named port`)
            const sourcePath = imported(port)?.split("#")[0] ?? ""
            const segments = sourcePath.split("/")
            const direction = segments.some(
              (s) => s === "outbound" || s === "outbound.ts",
            )
              ? "outbound"
              : segments.some((s) => s === "inbound" || s === "inbound.ts")
                ? "inbound"
                : undefined
            if (!direction)
              throw new Error(
                `${file}: port ${port.text} must be imported from inbound or outbound`,
              )
            const portId = `port:${name}/${direction}/${port.text}`
            if (!options.allowAmbiguousPorts) add(portId)
            return portId
          })
          .sort()
        providers.push({
          id: providerId,
          constructor: ctor.text,
          scope: "application",
          ports,
          source: {
            file: path
              .relative(root, provide.getSourceFile().fileName)
              .split(path.sep)
              .join("/"),
            line:
              provide
                .getSourceFile()
                .getLineAndCharacterOfPosition(provide.getStart()).line + 1,
          },
        })
      }
      providers.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
      modules.push({ id, providers })
    }
  }
  modules.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
  return { irVersion: "1.0", language: "typescript", modules }
}
