import ts from "typescript"

export type WireShape =
  | { kind: "string" | "number" | "boolean" }
  | { kind: "array"; element: WireShape }
  | {
      kind: "record"
      fields: { native: string; wire: string; shape: WireShape }[]
    }
export type TypedMethod = {
  method: string
  parameters: { native: string; wire: string; shape: WireShape }[]
  output: WireShape
}

const identifier = /^[A-Za-z][A-Za-z0-9_]*$/
function wireName(name: string): string {
  if (!identifier.test(name) || name.endsWith("_") || name.includes("__"))
    throw new Error("unsupported port field; write an explicit handler and DTO")
  const wire = name
    .replace(/([A-Z])([A-Z][a-z])/g, "$1_$2")
    .replace(/([a-z0-9])([A-Z])/g, "$1_$2")
    .toLowerCase()
  const forbidden = new Set([
    "password",
    "passwd",
    "secret",
    "token",
    "credential",
    "credentials",
    "private",
    "authorization",
    "cookie",
    "dsn",
    "ssn",
    "redacted",
  ])
  if (
    wire.split("_").some((part) => forbidden.has(part)) ||
    /(?:^|_)(?:api|access|client|encryption|signing)_key(?:_|$)/.test(wire)
  )
    throw new Error("sensitive port field; write an explicit handler and DTO")
  return wire
}

/** Derive a closed transport shape from one explicit Effect service method. */
export function typedMethod(
  program: ts.Program,
  file: string,
  symbol: string,
): TypedMethod {
  const checker = program.getTypeChecker(),
    source = program.getSourceFile(file)
  const declaration = source?.statements.find(
    (node) => ts.isClassDeclaration(node) && node.name?.text === symbol,
  )
  if (
    !source ||
    !declaration ||
    !ts.isClassDeclaration(declaration) ||
    !declaration.name
  )
    throw new Error(
      "cannot inspect inbound port; install dependencies and declare an explicit handler",
    )
  const classSymbol = checker.getSymbolAtLocation(declaration.name)
  const classType =
    classSymbol && checker.getTypeOfSymbolAtLocation(classSymbol, declaration)
  const service = classType?.getProperty("Service")
  const shape =
    service && checker.getTypeOfSymbolAtLocation(service, declaration)
  const members = shape?.getProperties() ?? []
  if (members.length !== 1)
    throw new Error(
      "inbound port must expose exactly one method for automatic transport generation; write an explicit handler",
    )
  const member = members[0]!,
    signatures = checker
      .getTypeOfSymbolAtLocation(member, declaration)
      .getCallSignatures()
  if (signatures.length !== 1)
    throw new Error("unsupported inbound method; write an explicit handler")
  wireName(member.name)
  const signature = signatures[0]!
  const inspected = new Set<ts.Node>()
  const inspectType = (node: ts.Node, depth = 0): void => {
    if (depth > 16 || inspected.has(node)) return
    inspected.add(node)
    if (
      ts
        .getJSDocTags(node)
        .some((tag) =>
          ["sensitive", "secret", "private", "internal"].includes(
            tag.tagName.text.toLowerCase(),
          ),
        )
    )
      throw new Error(
        "sensitive port type requires an explicit handler and DTO",
      )
    if (ts.isTypeReferenceNode(node)) {
      const name = ts.isIdentifier(node.typeName)
        ? node.typeName
        : node.typeName.right
      wireName(name.text)
      let referenced = checker.getSymbolAtLocation(name)
      if (referenced?.flags && referenced.flags & ts.SymbolFlags.Alias)
        referenced = checker.getAliasedSymbol(referenced)
      for (const target of referenced?.declarations ?? [])
        if (
          (ts.isTypeAliasDeclaration(target) ||
            ts.isInterfaceDeclaration(target)) &&
          !target.getSourceFile().isDeclarationFile &&
          !target.getSourceFile().fileName.includes("/node_modules/")
        )
          inspectType(target, depth + 1)
    }
    ts.forEachChild(node, (child) => inspectType(child, depth + 1))
  }
  const declaredSignature = signature.getDeclaration()
  if (
    declaredSignature?.type &&
    ts.isTypeReferenceNode(declaredSignature.type)
  ) {
    const output = declaredSignature.type.typeArguments?.[0]
    if (output) inspectType(output)
  }
  for (const parameter of signature.parameters)
    for (const node of parameter.declarations ?? [])
      if (ts.isParameter(node) && node.type) inspectType(node.type)
  if (signature.typeParameters?.length)
    throw new Error("generic inbound methods require an explicit handler")
  let nodes = 0
  const convert = (
    type: ts.Type,
    depth = 0,
    active = new Set<ts.Type>(),
  ): WireShape => {
    if (++nodes > 64 || depth > 6 || active.has(type))
      throw new Error(
        "recursive or complex port types require an explicit handler",
      )
    if (type.flags & ts.TypeFlags.String) return { kind: "string" }
    if (type.flags & ts.TypeFlags.Number) return { kind: "number" }
    if (type.flags & ts.TypeFlags.Boolean) return { kind: "boolean" }
    if (
      type.isUnionOrIntersection() ||
      type.flags &
        (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.Never)
    )
      throw new Error(
        "unsupported port type; write an explicit handler and DTO",
      )
    if (checker.isArrayType(type)) {
      const element = checker.getTypeArguments(type as ts.TypeReference)[0]
      if (!element) throw new Error("array element type is required")
      return {
        kind: "array",
        element: convert(element, depth + 1, new Set(active).add(type)),
      }
    }
    if (
      !(type.flags & ts.TypeFlags.Object) ||
      checker.isTupleType(type) ||
      type.getCallSignatures().length ||
      type.getStringIndexType() ||
      type.getNumberIndexType()
    )
      throw new Error(
        "unsupported port type; write an explicit handler and DTO",
      )
    const properties = type.getProperties()
    if (!properties.length)
      throw new Error(
        "empty or opaque port records require an explicit handler and DTO",
      )
    const names = new Set<string>()
    const fields = properties.map((property) => {
      const name = property.name,
        wire = wireName(name)
      if (
        names.has(wire) ||
        property.flags & ts.SymbolFlags.Optional ||
        property.declarations?.some(
          (node) =>
            ts
              .getJSDocTags(node)
              .some((tag) =>
                ["sensitive", "secret", "private", "internal"].includes(
                  tag.tagName.text.toLowerCase(),
                ),
              ) ||
            (ts.canHaveModifiers(node) &&
              ts
                .getModifiers(node)
                ?.some(
                  (mod) =>
                    mod.kind === ts.SyntaxKind.PrivateKeyword ||
                    mod.kind === ts.SyntaxKind.ProtectedKeyword,
                )),
        )
      )
        throw new Error(
          "ambiguous, optional or private port field; write an explicit handler and DTO",
        )
      names.add(wire)
      return {
        native: name,
        wire,
        shape: convert(
          checker.getTypeOfSymbolAtLocation(property, declaration),
          depth + 1,
          new Set(active).add(type),
        ),
      }
    })
    return { kind: "record", fields }
  }
  const parameters = signature.parameters.map((parameter) => {
    if (
      parameter.flags & ts.SymbolFlags.Optional ||
      parameter.declarations?.some(
        (node) =>
          ts.isParameter(node) &&
          (node.dotDotDotToken || node.questionToken || node.initializer),
      )
    )
      throw new Error(
        "optional or variadic port parameters require an explicit handler",
      )
    return {
      native: parameter.name,
      wire: wireName(parameter.name),
      shape: convert(checker.getTypeOfSymbolAtLocation(parameter, declaration)),
    }
  })
  if (
    new Set(parameters.map((parameter) => parameter.wire)).size !==
    parameters.length
  )
    throw new Error("port parameter names collide; write an explicit handler")
  const result = signature.getReturnType()
  if (
    result.symbol?.name !== "Effect" ||
    !result.getProperty("~effect/Effect") ||
    !(result.flags & ts.TypeFlags.Object)
  )
    throw new Error(
      "inbound method must return an Effect; write an explicit handler",
    )
  const arguments_ = checker.getTypeArguments(result as ts.TypeReference)
  if (arguments_.length < 3 || !(arguments_[2]!.flags & ts.TypeFlags.Never))
    throw new Error(
      "inbound method has unresolved Effect dependencies; write an explicit handler",
    )
  return { method: member.name, parameters, output: convert(arguments_[0]!) }
}

export function shapeSchema(shape: WireShape): string {
  switch (shape.kind) {
    case "string":
      return "Schema.String"
    case "number":
      return "Schema.Finite"
    case "boolean":
      return "Schema.Boolean"
    case "array":
      return `Schema.Array(${shapeSchema(shape.element)})`
    case "record":
      return `Schema.Struct({ ${shape.fields.map((field) => `${JSON.stringify(field.wire)}: ${shapeSchema(field.shape)}`).join(", ")} })`
  }
}
export function shapeProjection(shape: WireShape, value: string): string {
  switch (shape.kind) {
    case "string":
    case "number":
    case "boolean":
      return value
    case "array":
      return `${value}.map(item => ${shapeProjection(shape.element, "item")})`
    case "record":
      return `({ ${shape.fields.map((field) => `${JSON.stringify(field.wire)}: ${shapeProjection(field.shape, `${value}.${field.native}`)}`).join(", ")} })`
  }
}
export function shapeSample(shape: WireShape, wire: boolean): string {
  switch (shape.kind) {
    case "string":
      return '"example"'
    case "number":
      return "1"
    case "boolean":
      return "true"
    case "array":
      return `[${shapeSample(shape.element, wire)}]`
    case "record":
      return `{ ${shape.fields.map((field) => `${JSON.stringify(wire ? field.wire : field.native)}: ${shapeSample(field.shape, wire)}`).join(", ")} }`
  }
}
export function shapeNative(shape: WireShape, value: string): string {
  switch (shape.kind) {
    case "string":
    case "number":
    case "boolean":
      return value
    case "array":
      return `${value}.map(item => ${shapeNative(shape.element, "item")})`
    case "record":
      return `({ ${shape.fields.map((field) => `${JSON.stringify(field.native)}: ${shapeNative(field.shape, `${value}.${field.wire}`)}`).join(", ")} })`
  }
}
