// Compiler-only reader for portable Effect schemas declared by native handlers.
import * as fs from "node:fs"
import * as path from "node:path"
import { createHash } from "node:crypto"
import ts from "typescript"
import { portableNumberLiteral } from "./numeric-literal.ts"

export type Checks = { min?: number; max?: number; minLength?: number; maxLength?: number; pattern?: string }
export type Literal = string | number | boolean | null
export type SchemaNode = (
  { kind: "string" | "number" | "integer" | "boolean" } |
  { kind: "literal"; values: Literal[] } |
  { kind: "record"; fields: { name: string; node: SchemaNode; optional: boolean }[] } |
  { kind: "array"; element: SchemaNode } |
  { kind: "union"; members: SchemaNode[] } |
  { kind: "nullable"; node: SchemaNode } |
  { kind: "ref"; name: string }
) & { checks?: Checks; finite?: boolean }

export type StartupString = string | { config: string } | { concat: StartupString[] }

export type Metadata = {
  method?: string
  operationId?: string
  readOnly?: boolean
  strictInput?: boolean
  validationStatus?: 422
  path?: StartupString
  toolName?: StartupString
  summary?: string
  declaredErrors?: string[]
}

export type HandlerSchema = {
  input?: SchemaNode
  output?: SchemaNode
  metadata: Metadata
  faultSource?: { file: string; line: number; column: number }
  definitions: Record<string, SchemaNode>
}

const methods = new Set(["GET", "POST", "PUT", "PATCH", "DELETE"])
const slug = /^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/
const toolName = /^[A-Za-z0-9_.-]{1,128}$/
const configKey = /^[a-z][a-z0-9_-]*(?:\.[a-z][a-z0-9_-]*)+$/
const errorID = /^[a-z][a-z0-9_.-]{0,79}$/
const unsafeFields = new Set(["__proto__", "prototype", "constructor"])

export class StaticTransportReader {
  private readonly root: string
  private program?: ts.Program
  private checker?: ts.TypeChecker
  private defaults: ts.CompilerOptions = { target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.NodeNext }
  constructor(root: string, program?: ts.Program) {
    this.root = fs.realpathSync(root)
    if (program) {
      this.program = program
      this.checker = program.getTypeChecker()
    }
  }

  useProgram(program: ts.Program): void {
    this.program = program
    this.checker = program.getTypeChecker()
  }

  read(feature: string, name: string, transport: "http" | "mcp"): HandlerSchema | undefined {
    if (!slug.test(feature) || !slug.test(name)) throw new Error("invalid static transport source")
    const file = path.join(this.root, "src/modules", feature, "adapters/inbound", transport, name + ".ts")
    if (!this.safe(file)) return undefined
    if (!this.program?.getSourceFile(file)) {
      const config = path.join(this.root, "tsconfig.json")
      if (fs.existsSync(config)) {
        const data = ts.readConfigFile(config, ts.sys.readFile)
        if (data.error) throw new Error("invalid TypeScript project configuration")
        const parsed = ts.parseJsonConfigFileContent(data.config, ts.sys, this.root)
        if (parsed.errors.length) throw new Error("invalid TypeScript project configuration")
        this.program = ts.createProgram([...new Set([...parsed.fileNames, file])], { ...parsed.options, noEmit: true })
      } else {
        this.program = ts.createProgram([file], this.defaults)
      }
      this.checker = this.program.getTypeChecker()
    }
    const source = this.program.getSourceFile(file)
    if (!source) throw new Error("transport source is unavailable")
    const checker = this.checker!
    const diagnostics = this.program.getSyntacticDiagnostics(source)
    if (diagnostics.length) throw this.invalid(source, "invalid native handler syntax")
    const exported = checker.getSymbolAtLocation(source)
    if (!exported) return undefined
    const declarations = new Map(checker.getExportsOfModule(exported).map((item) => [item.name, item]))
    const input = declarations.get("Input"), output = declarations.get("Output"), settings = declarations.get("Metadata")
    const legacyErrors = declarations.get("declaredErrors")
    if (!input && !output && !settings && !legacyErrors) return undefined
    if (!!input !== !!output || !!settings && !input) throw this.invalid(source, "native transport must export both Input and Output schemas")
    if (input && !declarations.has("handle")) throw this.invalid(source, "typed native transport must export handle")
    const parser = new Parser(this.root, checker)
    const value = (symbol: ts.Symbol) => parser.declaration(symbol, source).initializer!
    const relative = path.relative(this.root, file).split(path.sep).join("/")
    const metadata = settings ? parseMetadata(value(settings), transport, source, relative) : {}
    if (metadata.declaredErrors === undefined && legacyErrors) {
      metadata.declaredErrors = readDeclaredErrors(value(legacyErrors), relative, source)
    }
    const descriptor: HandlerSchema = { metadata, definitions: parser.definitions }
    const faultDeclaration = settings ?? legacyErrors
    if (faultDeclaration) {
      const node = parser.declaration(faultDeclaration, source)
      const locations = source.getLineAndCharacterOfPosition(node.getStart(source))
      descriptor.faultSource = { file: relative,
        line: locations.line + 1, column: locations.character + 1 }
    }
    if (input && output) {
      descriptor.input = parser.schema(value(input), 0)
      descriptor.output = parser.schema(value(output), 0)
      if (transport === "mcp") {
        const visited = new Set<string>()
        let current = descriptor.input
        while (current.kind === "ref" && !visited.has(current.name)) {
          visited.add(current.name)
          current = descriptor.definitions[current.name]!
        }
        if (current.kind !== "record") throw this.invalid(source, "MCP input requires a record schema")
      }
    }
    return descriptor
  }

  private safe(file: string): boolean {
    const relative = path.relative(this.root, file).split(path.sep)
    let item = this.root
    for (const part of relative) {
      item = path.join(item, part)
      try {
        if (fs.lstatSync(item).isSymbolicLink()) throw new Error("symbolic links are forbidden in native handler paths")
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === "ENOENT") return false
        throw error
      }
    }
    return true
  }
  private invalid(source: ts.SourceFile, message: string) {
    return new Error(`${path.relative(this.root, source.fileName)}: ${message}`)
  }
}

function unwrap(expr: ts.Expression): ts.Expression {
  while (ts.isParenthesizedExpression(expr) || ts.isAsExpression(expr) || ts.isSatisfiesExpression(expr))
    expr = expr.expression
  return expr
}

function readDeclaredErrors(raw: ts.Expression, file: string, source: ts.SourceFile): string[] {
  const value = unwrap(raw)
  const fail = (): never => {
    const where = source.getLineAndCharacterOfPosition(value.getStart(source))
    throw new Error(`GRT503 ${file}:${where.line + 1}:${where.character + 1}: Declared public faults must be distinct literal codes`)
  }
  if (!ts.isArrayLiteralExpression(value)) return fail()
  const codes = value.elements.map(item => {
    if (!ts.isStringLiteral(item) || !errorID.test(item.text)) return fail()
    return item.text
  })
  if (new Set(codes).size !== codes.length) return fail()
  return codes
}

function readStartupString(raw: ts.Expression, fail: () => never, depth = 0): StartupString {
  const node = unwrap(raw)
  if (depth > 16) return fail()
  if (ts.isStringLiteral(node)) return node.text
  if (!ts.isObjectLiteralExpression(node) || node.properties.length !== 1) return fail()
  const property = node.properties[0]!
  if (!ts.isPropertyAssignment(property) || !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name))) return fail()
  const value = unwrap(property.initializer)
  if (property.name.text === "config" && ts.isStringLiteral(value) && configKey.test(value.text)) return { config: value.text }
  if (property.name.text === "concat" && ts.isArrayLiteralExpression(value) && value.elements.length && value.elements.length <= 32)
    return { concat: value.elements.map(item => readStartupString(item, fail, depth + 1)) }
  return fail()
}

function parseMetadata(raw: ts.Expression, transport: string, source: ts.SourceFile, file: string): Metadata {
  const expr = unwrap(raw)
  const fail = () => { throw new Error(`${file}: invalid static transport metadata`) }
  if (!ts.isObjectLiteralExpression(expr)) return fail()
  const result: Metadata = {}
  const seen = new Set<string>()
  for (const property of expr.properties) {
    if (!ts.isPropertyAssignment(property) || !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name))) return fail()
    const key = property.name.text
    if (seen.has(key)) return fail()
    seen.add(key)
    const value = unwrap(property.initializer)
    if (key === "declaredErrors") {
      result.declaredErrors = readDeclaredErrors(value, file, source)
      continue
    }
    if (key === "path" && transport === "http" || key === "toolName" && transport === "mcp") {
      const expression = readStartupString(value, fail)
      if (typeof expression === "string" && !validTransportAddress(transport, expression)) return fail()
      result[key] = expression
      continue
    }
    if (key === "readOnly" && transport === "mcp" && (value.kind === ts.SyntaxKind.TrueKeyword || value.kind === ts.SyntaxKind.FalseKeyword)) { result.readOnly = value.kind === ts.SyntaxKind.TrueKeyword; continue }
    if (key === "strictInput" && (value.kind === ts.SyntaxKind.TrueKeyword || value.kind === ts.SyntaxKind.FalseKeyword)) { result.strictInput = value.kind === ts.SyntaxKind.TrueKeyword; continue }
    if (key === "validationStatus" && transport === "http" && ts.isNumericLiteral(value) && value.text === "422") { result.validationStatus = 422; continue }
    if (!ts.isStringLiteral(value)) return fail()
    const text = value.text
    if (key === "operationId" && transport === "http" && /^[A-Za-z][A-Za-z0-9_.-]{0,127}$/.test(text)) result.operationId = text
    else if (key === "method" && transport === "http" && methods.has(text)) result.method = text
    else if (key === "summary" && text.length > 0 && text.length <= 512 && !/[\x00-\x1f\x7f]/.test(text)) result.summary = text
    else return fail()
  }
  return result
}

export function validTransportAddress(transport: "http" | "mcp", value: string): boolean {
  return transport === "http" ? validPath(value) : toolName.test(value)
}

function validPath(value: string): boolean {
  if (["/healthz", "/readyz", "/openapi.json", "/docs", "/mcp"].some(prefix => value === prefix || value.startsWith(prefix + "/"))) return false
  if (value.length > 512 || !value.startsWith("/") || value.includes("//")) return false
  return value.split("/").every((part) => part !== "." && part !== ".." && /^[A-Za-z0-9._~-]*$/.test(part))
}

class Parser {
  readonly definitions: Record<string, SchemaNode> = Object.create(null)
  private readonly active = new Map<string, number>()
  private nodes = 0
  private readonly root: string
  private readonly checker: ts.TypeChecker
  constructor(root: string, checker: ts.TypeChecker) { this.root = root; this.checker = checker }

  declaration(symbol: ts.Symbol, at: ts.Node): ts.VariableDeclaration {
    if (symbol.flags & ts.SymbolFlags.Alias) symbol = this.checker.getAliasedSymbol(symbol)
    const declaration = symbol.valueDeclaration
    if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer ||
      !(declaration.parent.flags & ts.NodeFlags.Const) ||
      !allowedSource(this.root, declaration.getSourceFile().fileName))
      return this.fail(at, "schema must refer to a project-local const declaration")
    return declaration
  }

  private fail(at: ts.Node, message: string): never {
    const file = at.getSourceFile()
    const { line, character } = file.getLineAndCharacterOfPosition(at.getStart())
    throw new Error(`${path.relative(this.root, file.fileName)}:${line + 1}:${character + 1}: ${message}`)
  }

  schema(raw: ts.Expression, suspensionDepth: number): SchemaNode {
    const node = unwrap(raw)
    if (++this.nodes > 2048) return this.fail(node, "native schema exceeds the static analysis limit")
    if (ts.isIdentifier(node)) {
      const builtin = this.schemaOperation(node)
      if (builtin) return this.scalar(node, builtin)
      const binding = this.checker.getSymbolAtLocation(node)
      if (!binding) return this.fail(node, "cannot resolve schema reference")
      const declaration = this.declaration(binding, node)
      const symbol = ts.isIdentifier(declaration.name) ? declaration.name.text : "schema"
      const label = symbol.replace(/[^A-Za-z0-9_]+/g, "-") || "schema"
      const source = declaration.getSourceFile()
      const file = path.relative(this.root, source.fileName).split(path.sep).join("/")
      const topLevel = ts.isVariableStatement(declaration.parent.parent) && declaration.parent.parent.parent === source
      const identity = file + ":" + symbol + (topLevel ? "" : ":" + declaration.name.getStart(source))
      const name = label + "-" + createHash("sha256").update(identity).digest("hex").slice(0, 10)
      if (this.active.has(name)) {
        if (suspensionDepth <= this.active.get(name)!) return this.fail(node, "recursive schemas must use Schema.suspend")
      } else if (!this.definitions[name]) {
        this.active.set(name, suspensionDepth)
        this.definitions[name] = this.schema(declaration.initializer!, suspensionDepth)
        this.active.delete(name)
      }
      return { kind: "ref", name }
    }
    if (ts.isPropertyAccessExpression(node)) {
      const operation = this.schemaOperation(node)
      if (operation) return this.scalar(node, operation)
    }
    if (!ts.isCallExpression(node)) return this.fail(node, "unsupported native Schema expression")
    const callee = node.expression
    if (ts.isPropertyAccessExpression(callee) && (callee.name.text === "check" || callee.name.text === "pipe") && !this.schemaOperation(callee)) {
      const base = this.schema(callee.expression, suspensionDepth)
      const refinements = callee.name.text === "pipe"
        ? node.arguments.flatMap((argument) => {
          if (!ts.isCallExpression(argument) || this.schemaOperation(argument.expression) !== "check")
            return this.fail(argument, "only Schema.check is supported in native schema pipelines")
          return [...argument.arguments]
        })
        : [...node.arguments]
      for (const refinement of refinements) this.refine(base, refinement)
      return base
    }
    switch (this.schemaOperation(callee)) {
      case "Struct": {
        const [fields] = node.arguments
        if (node.arguments.length !== 1 || !fields || !ts.isObjectLiteralExpression(fields)) return this.fail(node, "Schema.Struct requires a static field object")
        const seen = new Set<string>()
        return { kind: "record", fields: fields.properties.map(property => {
          if (!ts.isPropertyAssignment(property) || !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name))) return this.fail(property, "schema field requires a static name and schema")
          const name = property.name.text
          if (unsafeFields.has(name) || seen.has(name)) return this.fail(property, "invalid or duplicate schema field")
          seen.add(name)
          let expression = unwrap(property.initializer), optional = false
          if (ts.isCallExpression(expression) && ["optional", "optionalKey"].includes(this.schemaOperation(expression.expression) ?? "")) {
            if (expression.arguments.length !== 1) return this.fail(expression, "optional schema field requires one schema")
            expression = expression.arguments[0]!
            optional = true
          }
          return { name, node: this.schema(expression, suspensionDepth), optional }
        }) }
      }
      case "Array": return { kind: "array", element: this.schema(this.single(node), suspensionDepth) }
      case "NullOr": return { kind: "nullable", node: this.schema(this.single(node), suspensionDepth) }
      case "Literal": return { kind: "literal", values: [this.literal(this.single(node))] }
      case "Literals": {
        const values = this.single(node)
        if (!ts.isArrayLiteralExpression(values) || values.elements.length === 0) return this.fail(node,"Schema.Literals requires a static nonempty literal list")
        const literals = values.elements.map(value => this.literal(value))
        if (new Set(literals).size !== literals.length) return this.fail(node,"duplicate schema literal")
        return { kind: "literal", values: literals }
      }
      case "Union": {
        const list = this.single(node)
        if (!ts.isArrayLiteralExpression(list) || list.elements.length < 2) return this.fail(node,"Schema.Union requires at least two static schemas")
        return { kind: "union", members: list.elements.map(member => this.schema(member, suspensionDepth)) }
      }
      case "suspend": {
        const callback = this.single(node)
        if (!ts.isArrowFunction(callback) || callback.parameters.length || !ts.isIdentifier(callback.body))
          return this.fail(node, "Schema.suspend requires an argument-free reference to a schema")
        return this.schema(callback.body, suspensionDepth+1)
      }
      default: return this.fail(node, "unsupported native Schema constructor")
    }
  }

  private single(node: ts.CallExpression): ts.Expression {
    if (node.arguments.length !== 1) return this.fail(node, "native schema constructor expects one argument")
    return node.arguments[0]!
  }

  private scalar(node: ts.Node, operation: string): SchemaNode {
    switch (operation) {
      case "String": return { kind: "string" }
      case "Number": return { kind: "number" }
      case "Finite": return { kind: "number", finite: true }
      case "Int": return { kind: "integer" }
      case "Boolean": return { kind: "boolean" }
      case "Null": return { kind: "literal", values: [null] }
      default: return this.fail(node, "unsupported native Schema primitive")
    }
  }

  private literal(raw: ts.Expression): Literal {
    const node = unwrap(raw)
    if (ts.isStringLiteral(node)) return node.text
    if (node.kind === ts.SyntaxKind.TrueKeyword) return true
    if (node.kind === ts.SyntaxKind.FalseKeyword) return false
    if (node.kind === ts.SyntaxKind.NullKeyword) return null
    let number: number | undefined
    if (ts.isNumericLiteral(node)) number = portableNumberLiteral(node.getText())
    if (ts.isPrefixUnaryExpression(node) && node.operator === ts.SyntaxKind.MinusToken && ts.isNumericLiteral(node.operand)) {
      const magnitude = portableNumberLiteral(node.operand.getText())
      if (magnitude !== undefined) number = -magnitude
    }
    if (number !== undefined) return number
    return this.fail(node, "schema value must be a portable literal")
  }

  private refine(base: SchemaNode, expression: ts.Expression) {
    if (!ts.isCallExpression(expression)) return this.fail(expression, "invalid native schema check")
    const operator = this.schemaOperation(expression.expression)
    const argument = this.single(expression)
    const names: Record<string, keyof Checks> = { isGreaterThanOrEqualTo: "min", isLessThanOrEqualTo: "max", isMinLength: "minLength", isMaxLength: "maxLength", isPattern: "pattern" }
    const key = operator && Object.hasOwn(names, operator) ? names[operator] : undefined
    if (!key) return this.fail(expression, "unsupported native schema check")
    const checks = base.checks ??= {}
    const kind = base.kind
    if (checks[key] !== undefined) return this.fail(expression, "duplicate native schema check")
    if (key === "pattern") {
      if (kind !== "string" || argument.kind !== ts.SyntaxKind.RegularExpressionLiteral) return this.fail(argument,"pattern requires a static string regex")
      const text = argument.getText()
      if (!text.endsWith("/")) return this.fail(argument,"regular expression flags are unsupported")
      checks.pattern = text.slice(1, -1)
      return
    }
    const value = this.literal(argument)
    if (typeof value !== "number") return this.fail(argument, "native numeric schema check requires a number")
    if (key === "minLength" || key === "maxLength") {
      if (!Number.isSafeInteger(value) || value < 0 || (kind !== "string" && kind !== "array"))
        return this.fail(argument, "length checks require a string or array schema and a nonnegative integer")
    } else if (kind !== "number" && kind !== "integer") return this.fail(argument, "numeric bounds require a number or integer schema")
    checks[key] = value
    if ((checks.min ?? -Infinity) > (checks.max ?? Infinity) || (checks.minLength ?? 0) > (checks.maxLength ?? Infinity))
      return this.fail(argument,"native schema bounds are inconsistent")
  }

  private schemaOperation(expression: ts.Expression): string | undefined {
    if (ts.isPropertyAccessExpression(expression) && ts.isIdentifier(expression.expression)) {
      const identity = this.checker.getSymbolAtLocation(expression.expression)
      for (const record of identity?.declarations ?? []) {
        if (ts.isImportSpecifier(record)) {
          const statement = record.parent.parent.parent
          if (isImportFrom(statement, "effect") && (record.propertyName ?? record.name).text === "Schema")
            return expression.name.text
        }
        if (ts.isNamespaceImport(record) && isImportFrom(record.parent.parent, "effect/Schema"))
          return expression.name.text
      }
    }
    if (ts.isIdentifier(expression)) {
      for (const record of this.checker.getSymbolAtLocation(expression)?.declarations ?? []) {
        if (ts.isImportSpecifier(record) && isImportFrom(record.parent.parent.parent,"effect/Schema"))
          return (record.propertyName ?? record.name).text
      }
    }
    return undefined
  }
}

function isImportFrom(node: ts.Node, name: string) {
  return ts.isImportDeclaration(node) && ts.isStringLiteral(node.moduleSpecifier) && node.moduleSpecifier.text === name
}

function allowedSource(root: string, file: string): boolean {
  const relative = path.relative(root, file)
  if (relative.startsWith("..") || path.isAbsolute(relative)) return false
  if (relative.split(path.sep).some(part => ["node_modules", "dist", ".groot"].includes(part))) return false
  return fs.realpathSync(file) === path.join(root, relative)
}
