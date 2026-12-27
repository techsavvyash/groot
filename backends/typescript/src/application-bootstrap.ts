import ts from "typescript"

const slug = /^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/

/** Shared, read-only bootstrap parser for generation and source inspection. */
export function parseBootstrap(source: ts.SourceFile) {
  if ((source as ts.SourceFile & { parseDiagnostics?: readonly ts.Diagnostic[] }).parseDiagnostics?.length)
    throw new Error("invalid native application source")
  const imports = new Map<string, string>()
  for (const statement of source.statements)
    if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier)) {
      const match = /^\.\.\/modules\/([^/]+)\/module\.js$/.exec(statement.moduleSpecifier.text)
      if (
        match &&
        slug.test(match[1]!) &&
        !statement.importClause?.isTypeOnly &&
        statement.importClause?.namedBindings &&
        ts.isNamedImports(statement.importClause.namedBindings)
      )
        for (const item of statement.importClause.namedBindings.elements)
          if (!item.isTypeOnly && (item.propertyName?.text ?? item.name.text) === "Module")
            imports.set(item.name.text, match[1]!)
    }
  const runtimeImports = new Map<string, string>()
  let transportsLocal: string | undefined
  for (const statement of source.statements)
    if (
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      statement.importClause?.namedBindings &&
      ts.isNamedImports(statement.importClause.namedBindings)
    )
      for (const item of statement.importClause.namedBindings.elements) {
        if (statement.moduleSpecifier.text === "@groot/typescript-runtime")
          runtimeImports.set(item.name.text, item.propertyName?.text ?? item.name.text)
        if (
          statement.moduleSpecifier.text === "./transports.js" &&
          (item.propertyName?.text ?? item.name.text) === "Transports"
        )
          transportsLocal = item.name.text
      }
  const declarations = source.statements
    .filter(ts.isVariableStatement)
    .filter(
      (s) =>
        s.modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword) &&
        s.declarationList.flags & ts.NodeFlags.Const,
    )
    .flatMap((s) => [...s.declarationList.declarations])
    .filter((d) => ts.isIdentifier(d.name) && d.name.text === "Application")
  if (declarations.length !== 1) throw new Error("expected one exported Application declaration")
  const initializer = declarations[0]!.initializer
  if (
    !initializer ||
    !ts.isCallExpression(initializer) ||
    !ts.isPropertyAccessExpression(initializer.expression) ||
    !ts.isIdentifier(initializer.expression.expression) ||
    runtimeImports.get(initializer.expression.expression.text) !== "Groot" ||
    initializer.expression.name.text !== "application" ||
    initializer.arguments.length !== 1 ||
    !ts.isObjectLiteralExpression(initializer.arguments[0]!)
  )
    throw new Error("unsupported application bootstrap declaration")
  let modules: ts.ArrayLiteralExpression | undefined, transports: ts.Expression | undefined
  let name: string | undefined
  const httpOptions = ["httpMiddleware", "cors"]
  const optional = ["access", "limits", "readiness", "telemetry", ...httpOptions]
  const seenProperties = new Set<string>()
  for (const prop of initializer.arguments[0]!.properties) {
    if (
      ts.isShorthandPropertyAssignment(prop) &&
      optional.includes(prop.name.text)
    ) {
      if (seenProperties.has(prop.name.text) || prop.objectAssignmentInitializer)
        throw new Error("unsupported application bootstrap property")
      seenProperties.add(prop.name.text)
      continue
    }
    if (
      !ts.isPropertyAssignment(prop) ||
      !ts.isIdentifier(prop.name) ||
      !["name", "modules", "transports", ...optional].includes(
        prop.name.text,
      ) ||
      seenProperties.has(prop.name.text)
    )
      throw new Error("unsupported application bootstrap property")
    seenProperties.add(prop.name.text)
    if (
      prop.name.text === "name" &&
      (!ts.isStringLiteral(prop.initializer) || !slug.test(prop.initializer.text))
    )
      throw new Error("invalid application name")
    if (prop.name.text === "name" && ts.isStringLiteral(prop.initializer)) name = prop.initializer.text
    if (prop.name.text === "modules" && ts.isArrayLiteralExpression(prop.initializer))
      modules = prop.initializer
    if (prop.name.text === "transports") transports = prop.initializer
  }
  if (!["name", "modules", "transports"].every((name) => seenProperties.has(name)))
    throw new Error("incomplete application bootstrap declaration")
  if (
    !modules ||
    !transports ||
    !ts.isIdentifier(transports) ||
    !transportsLocal ||
    transports.text !== transportsLocal
  )
    throw new Error("unsupported application bootstrap declaration")
  const names = modules.elements.map((element) => {
    if (!ts.isIdentifier(element) || !imports.has(element.text))
      throw new Error("unsupported application module reference")
    return imports.get(element.text)!
  })
  if (new Set(names).size !== names.length) throw new Error("duplicate application module")
  return { name: name!, modules, names, httpOptions: httpOptions.filter(key => seenProperties.has(key)) }
}
