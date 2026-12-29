import * as fs from "node:fs"
import * as path from "node:path"
import { fileURLToPath } from "node:url"
import ts from "typescript"
import { portableNumberLiteral } from "./numeric-literal.ts"

type Value =
  null | boolean | string | number | Value[] | { [key: string]: Value }
type Definition = {
  key: string
  type: string
  lifecycle: string
  [key: string]: Value
}
export function inspectConfig(root: string, visit?: (definition: Definition, call: ts.CallExpression) => void): Definition[] {
  const modules = path.join(path.resolve(root), "src/modules")
  if (!fs.existsSync(modules)) return []
  const out: Definition[] = []
  const configFiles: string[] = []
  for (const entry of fs.readdirSync(modules, { withFileTypes: true }).sort((a,b) => a.name < b.name ? -1 : a.name > b.name ? 1 : 0)) {
    if (!entry.isDirectory()) continue
    const file = path.join(modules, entry.name, "config.ts")
    if (fs.existsSync(file)) configFiles.push(file)
    const familyDir = path.join(modules, entry.name, "families")
    if (fs.existsSync(familyDir)) for (const name of fs.readdirSync(familyDir).sort()) if (name.endsWith("-config.ts")) configFiles.push(path.join(familyDir, name))
  }
  for (const file of configFiles) {
    const source = ts.createSourceFile(
      file,
      fs.readFileSync(file, "utf8"),
      ts.ScriptTarget.Latest,
      true,
    )
    const fail = (node: ts.Node, message: string): never => {
      const p = source.getLineAndCharacterOfPosition(node.getStart(source))
      throw new Error(
        `${path.relative(root, file)}:${p.line + 1}:${p.character + 1}: ${message}`,
      )
    }
    const diagnostics = (
      source as ts.SourceFile & { parseDiagnostics?: readonly ts.Diagnostic[] }
    ).parseDiagnostics
    if (diagnostics?.length) fail(source, "invalid TypeScript source")
    const variables = new Map<string, ts.Expression>()
    const mutable = new Set<string>()
    const configNames = new Set<string>()
    for (const stmt of source.statements) {
      if (
        ts.isImportDeclaration(stmt) &&
        ts.isStringLiteral(stmt.moduleSpecifier) &&
        stmt.moduleSpecifier.text === "@groot/typescript-runtime"
      ) {
        const bindings = stmt.importClause?.namedBindings
        if (bindings && ts.isNamedImports(bindings))
          for (const el of bindings.elements)
            if ((el.propertyName?.text ?? el.name.text) === "Config")
              configNames.add(el.name.text)
      }
      if (ts.isVariableStatement(stmt))
        for (const d of stmt.declarationList.declarations)
          if (ts.isIdentifier(d.name) && d.initializer) {
            if (stmt.declarationList.flags & ts.NodeFlags.Const)
              variables.set(d.name.text, d.initializer)
            else mutable.add(d.name.text)
          }
    }
    function rootName(node: ts.Node): string | undefined {
      while (
        ts.isPropertyAccessExpression(node) ||
        ts.isElementAccessExpression(node)
      )
        node = node.expression
      return ts.isIdentifier(node) ? node.text : undefined
    }
    function rejectMutation(node: ts.Node): void {
      if (
        ts.isBinaryExpression(node) &&
        node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
        node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
      ) {
        const name = rootName(node.left)
        if (name && variables.has(name))
          fail(node, "configuration constant may be mutated")
      }
      if (
        (ts.isPrefixUnaryExpression(node) ||
          ts.isPostfixUnaryExpression(node)) &&
        (node.operator === ts.SyntaxKind.PlusPlusToken ||
          node.operator === ts.SyntaxKind.MinusMinusToken)
      ) {
        const name = rootName(node.operand)
        if (name && variables.has(name))
          fail(node, "configuration constant may be mutated")
      }
      if (
        ts.isCallExpression(node) &&
        ts.isPropertyAccessExpression(node.expression)
      ) {
        const name = rootName(node.expression.expression)
        if (
          name &&
          variables.has(name) &&
          [
            "push",
            "pop",
            "shift",
            "unshift",
            "splice",
            "sort",
            "reverse",
            "fill",
            "copyWithin",
          ].includes(node.expression.name.text)
        )
          fail(node, "configuration constant may be mutated")
      }
      ts.forEachChild(node, rejectMutation)
    }
    rejectMutation(source)
    function unwrap(expr: ts.Expression): ts.Expression {
      while (
        ts.isParenthesizedExpression(expr) ||
        ts.isAsExpression(expr) ||
        ts.isSatisfiesExpression(expr)
      )
        expr = expr.expression
      return expr
    }
    function literal(expr: ts.Expression, stack = new Set<string>()): Value {
      expr = unwrap(expr)
      if (ts.isStringLiteral(expr) || ts.isNoSubstitutionTemplateLiteral(expr))
        return expr.text
      const operand = ts.isPrefixUnaryExpression(expr) && expr.operator === ts.SyntaxKind.MinusToken
        ? expr.operand
        : undefined
      const numeric = operand ?? expr
      if (ts.isNumericLiteral(numeric)) {
        const n = portableNumberLiteral(numeric.getText())
        if (n === undefined || !Number.isSafeInteger(n))
          return fail(expr, "expected safe numeric literal")
        return operand ? -n : n
      }
      if (expr.kind === ts.SyntaxKind.TrueKeyword) return true
      if (expr.kind === ts.SyntaxKind.FalseKeyword) return false
      if (ts.isIdentifier(expr)) {
        if (mutable.has(expr.text))
          return fail(expr, "configuration constants must be immutable")
        const value = variables.get(expr.text)
        if (!value || stack.has(expr.text))
          return fail(expr, "expected static constant")
        const next = new Set(stack)
        next.add(expr.text)
        return literal(value, next)
      }
      if (ts.isArrayLiteralExpression(expr))
        return expr.elements.map((element) => {
          if (ts.isSpreadElement(element))
            return fail(element, "spread is unsupported")
          return literal(element, stack)
        })
      if (ts.isObjectLiteralExpression(expr)) {
        const result: Record<string, Value> = {}
        for (const prop of expr.properties) {
          if (
            !ts.isPropertyAssignment(prop) ||
            !(ts.isIdentifier(prop.name) || ts.isStringLiteral(prop.name))
          )
            return fail(prop, "expected explicit property")
          const key = prop.name.text
          if (key in result) return fail(prop, "duplicate property")
          result[key] = literal(prop.initializer, stack)
        }
        return result
      }
      return fail(expr, "expected static literal")
    }
    function method(
      expr: ts.Expression,
      name?: string,
    ): ts.CallExpression | undefined {
      expr = unwrap(expr)
      if (
        !ts.isCallExpression(expr) ||
        !ts.isPropertyAccessExpression(expr.expression) ||
        !ts.isIdentifier(expr.expression.expression) ||
        !configNames.has(expr.expression.expression.text)
      )
        return undefined
      if (name && expr.expression.name.text !== name) return undefined
      return expr
    }
    for (const stmt of source.statements) {
      if (
        !ts.isVariableStatement(stmt) ||
        !stmt.modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword)
      )
        continue
      for (const decl of stmt.declarationList.declarations) {
        if (!decl.initializer) continue
        const group = method(decl.initializer, "group")
        if (!group) continue
        if (!(stmt.declarationList.flags & ts.NodeFlags.Const))
          fail(decl, "configuration group must be const")
        if (group.arguments.length !== 2)
          fail(group, "expected Config.group(prefix, fields)")
        const prefix = literal(group.arguments[0]!)
        if (
          typeof prefix !== "string" ||
          !/^[a-z][a-z0-9_-]*(?:\.[a-z][a-z0-9_-]*)*$/.test(prefix)
        )
          return fail(group, "invalid group prefix")
        let fields = unwrap(group.arguments[1]!)
        if (ts.isIdentifier(fields)) {
          const init = variables.get(fields.text)
          if (!init || mutable.has(fields.text))
            return fail(fields, "expected const field object")
          fields = unwrap(init)
        }
        if (!ts.isObjectLiteralExpression(fields))
          return fail(fields, "expected static field object")
        for (const prop of fields.properties) {
          if (!ts.isPropertyAssignment(prop))
            return fail(prop, "expected explicit configuration field")
          let call = method(prop.initializer)
          if (call && ts.isPropertyAccessExpression(call.expression) && call.expression.name.text === "refine") {
            if (call.arguments.length !== 2 || !call.arguments[0]) return fail(call, "expected static refinement")
            call = method(call.arguments[0])
          }
          if (!call || !ts.isPropertyAccessExpression(call.expression))
            return fail(prop, "expected Config field declaration")
          const types: Record<string, string> = {
            string: "string",
            secret: "string",
            boolean: "bool",
            integer: "int",
            int64: "int64",
            duration: "duration",
            enum: "enum",
            provider: "provider",
          }
          const methodName = call.expression.name.text,
            type = types[methodName]
          if (!type || call.arguments.length < 1 || call.arguments.length > 2)
            return fail(call, "unsupported Config field declaration")
          const key = literal(call.arguments[0]!)
          if (
            typeof key !== "string" ||
            !/^[a-z][a-z0-9_-]*(?:\.[a-z][a-z0-9_-]*)*$/.test(key)
          )
            return fail(call, "invalid key")
          const options = call.arguments[1] ? literal(call.arguments[1]) : {}
          if (!options || typeof options !== "object" || Array.isArray(options))
            return fail(call, "expected static options")
          const allowed = new Set([
            "default",
            "min",
            "max",
            "required",
            "sensitive",
            "lifecycle",
            "values",
            "aliases",
            "description",
            "when",
          ])
          for (const name of Object.keys(options))
            if (!allowed.has(name)) fail(call, `unknown option ${name}`)
          if (
            (methodName === "secret" || options.sensitive === true) &&
            "default" in options
          )
            return fail(call, "sensitive defaults are not allowed")
          const lifecycle = options.lifecycle ?? "startup"
          if (lifecycle !== "startup" && lifecycle !== "reloadable")
            return fail(call, "invalid lifecycle")
          if (Array.isArray(options.aliases))
            options.aliases = options.aliases.map((alias) =>
              typeof alias === "string" && !alias.startsWith("GROOT_")
                ? `${prefix}.${alias}`
                : alias,
            )
          const definition: Definition = {
            ...options,
            key: `${prefix}.${key}`,
            type,
            lifecycle,
          }
          if (methodName === "secret") definition.sensitive = true
          visit?.(definition, call)
          out.push(definition)
        }
      }
    }
  }
  out.sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0))
  for (let i = 1; i < out.length; i++)
    if (out[i - 1]!.key === out[i]!.key)
      throw new Error(`duplicate configuration key ${out[i]!.key}`)
  return out
}
if (
  process.argv[1] &&
  fs.existsSync(process.argv[1]) &&
  fs.realpathSync(process.argv[1]) ===
    fs.realpathSync(fileURLToPath(import.meta.url))
) {
  try {
    if (!process.argv[2]) throw new Error("usage: config-cli.ts <project-dir>")
    process.stdout.write(JSON.stringify(inspectConfig(process.argv[2])) + "\n")
  } catch (error) {
    console.error(error instanceof Error ? error.message : error)
    process.exitCode = 1
  }
}
