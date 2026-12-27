import * as path from "node:path"
import { createHash } from "node:crypto"
import ts from "typescript"

type Row = Record<string, unknown>
const byText = (left: string, right: string) => left < right ? -1 : left > right ? 1 : 0
const idPart = (value: string) => value.replace(/[^A-Za-z0-9_.-]+/g, "-").replace(/^[.-]+|[.-]+$/g, "") || "anonymous"

export function nativeTypes(root: string, program: ts.Program, ports: Row[], modules: Row[], output: Row[]) {
  const checker = program.getTypeChecker()
  let completePortShapes = true
  const moduleIDs = new Set(modules.map((module) => String(module.id)))
  const known = new Map<string, Map<ts.Type, string>>()
  const ids = new Set<string>(output.map((row) => String(row.id)))
  function describe(moduleId: string, type: ts.Type): string {
    const registered = known.get(moduleId) ?? new Map<ts.Type, string>()
    known.set(moduleId, registered)
    const prior = registered.get(type)
    if (prior) return prior
    const rawName = checker.typeToString(type, undefined, ts.TypeFormatFlags.NoTruncation).replaceAll(root, "")
    const symbol = type.aliasSymbol ?? type.getSymbol()
    const declaration = symbol?.getDeclarations()?.[0]
    const sourceFile = declaration?.getSourceFile().fileName
    const local = sourceFile?.startsWith(root + path.sep) && !sourceFile.includes(path.sep + "node_modules" + path.sep)
    const context = local ? `${path.relative(root, sourceFile!).split(path.sep).join("/")}/${declarationIdentity(declaration!)}` : ""
    const hash = createHash("sha256").update(rawName + "\x00" + context).digest("hex").slice(0, 10)
    const id = `type:${moduleId.slice(7)}/domain/${idPart(rawName.slice(0, 35))}-${hash}`
    registered.set(type, id)
    if (ids.has(id)) return id
    ids.add(id)
    const row: Row = { id, moduleId, space: "domain", kind: "unknown", name: rawName || "anonymous", reason: "unsupported TypeScript type", evidence: "native" }
    output.push(row)
    const set = (kind: string, fields: Row = {}) => { delete row.reason; Object.assign(row, { kind }, fields) }
    const one = (value: unknown) => set("literal", { values: [value] })
    if ((type.flags & ts.TypeFlags.Null) !== 0) one(null)
    else if (type.isStringLiteral()) one(type.value)
    else if (type.isNumberLiteral()) {
      if (Number.isFinite(type.value) && (!Number.isInteger(type.value) || Number.isSafeInteger(type.value))) one(type.value)
      else row.reason = "non-finite or unsafe numeric TypeScript literal"
    }
    else if ((type.flags & ts.TypeFlags.BooleanLiteral) !== 0) one(rawName === "true")
    else if (rawName === "boolean" || (type.flags & (ts.TypeFlags.String | ts.TypeFlags.Number | ts.TypeFlags.BigInt | ts.TypeFlags.Boolean)) !== 0)
      set("scalar", { representation: rawName })
    else if (type.isUnionOrIntersection()) {
      const members = [...new Set(type.types.map((member) => describe(moduleId, member)))].sort(byText)
      if (members.length > 0) set(type.isUnion() ? "union" : "intersection", { memberTypeIds: members })
    } else if (checker.isTupleType(type)) {
      const members = checker.getTypeArguments(type as ts.TypeReference).map((member) => describe(moduleId, member))
      if (members.length > 0) set("tuple", { memberTypeIds: members })
    } else if (checker.isArrayType(type)) {
      const [element] = checker.getTypeArguments(type as ts.TypeReference)
      if (element) set("list", { elementTypeId: describe(moduleId, element) })
    } else if ((type.flags & ts.TypeFlags.TypeParameter) !== 0) set("parameter")
    else if ((type.flags & ts.TypeFlags.Object) !== 0) {
      const args = checker.getTypeArguments(type as ts.TypeReference)
      const name = symbol?.getName()
      if ((name === "Map" || name === "ReadonlyMap") && args[0] && args[1])
        set("map", { keyTypeId: describe(moduleId, args[0]), elementTypeId: describe(moduleId, args[1]) })
      else if ((name === "Set" || name === "ReadonlySet") && args[0])
        set("set", { elementTypeId: describe(moduleId, args[0]) })
      else if (args.length > 0 && name === "Stream")
        set("stream", { elementTypeId: describe(moduleId, args[0]!) })
      else if (args.length > 0 && !local)
        set("generic", { argumentTypeIds: args.map((argument) => describe(moduleId, argument)) })
      else if (local || !declaration) {
        const fields = checker.getPropertiesOfType(type).slice().sort((a,b)=>byText(a.getName(),b.getName())).flatMap((property) => {
          const node = property.valueDeclaration ?? property.getDeclarations()?.[0]
          if (!node) { completePortShapes = false; return [] }
          const fieldType = checker.getTypeOfSymbolAtLocation(property, node)
          const nullable = fieldType.isUnion()
            ? fieldType.types.some((item) => (item.flags & ts.TypeFlags.Null) !== 0)
            : (fieldType.flags & ts.TypeFlags.Null) !== 0
          return [{ name: property.getName(), typeId: describe(moduleId, fieldType), optional: (property.flags & ts.SymbolFlags.Optional) !== 0, nullable }]
        })
        set("record", { fields })
      }
    }
    return id
  }
  function addPort(moduleId: string, direction: string, name: string, source: ts.SourceFile, location: ts.Node) {
    const id = `port:${moduleId.slice(7)}/${direction}/${name}`
    let port = ports.find((entry) => entry.id === id)
    if (!port) {
      port = { id, moduleId, direction, visibility: "private", evidence: "native" }
      ports.push(port)
    }
    port.source = {file: path.relative(root, source.fileName).split(path.sep).join("/"), line: source.getLineAndCharacterOfPosition(location.getStart(source)).line + 1}
    return port
  }
  type Declaration = {source:ts.SourceFile,node:ts.Node,moduleId:string}
  const declarations: Declaration[] = []
  const portSymbols = new Map<ts.Symbol, Row>()
  const declaredPortIds = new Set<string>()
  function unwrap(value: ts.Expression): ts.Expression {
    while (ts.isParenthesizedExpression(value) || ts.isAsExpression(value) ||
      ts.isSatisfiesExpression(value) || ts.isTypeAssertionExpression(value)) value = value.expression
    return value
  }
  for (const source of program.getSourceFiles()) {
    const relative = path.relative(root, source.fileName).split(path.sep).join("/")
    const match = /^src\/modules\/([^/]+)\/ports\/(inbound|outbound)\//.exec(relative)
    if (match) {
      const moduleId = "module:" + match[1]
      if (!moduleIDs.has(moduleId)) { completePortShapes = false; continue }
      let found = false
      for (const node of source.statements) {
        if (!ts.isClassDeclaration(node) || !node.name) continue
        let contract: ts.TypeNode | undefined
        function search(part:ts.Node):void {
          if (ts.isCallExpression(part) && ts.isPropertyAccessExpression(part.expression) &&
            part.expression.name.text === "Service" && part.typeArguments?.[1]) {
            const imported = checker.getSymbolAtLocation(part.expression.name)
            if (imported?.declarations?.some((item)=>item.getSourceFile().fileName.replaceAll("\\","/").includes("/effect/")))
              contract = part.typeArguments[1]
          }
          if (!contract) ts.forEachChild(part,search)
        }
        for (const heritage of node.heritageClauses ?? []) search(heritage)
        if (!contract) { completePortShapes = false; continue }
        found = true
        const id = `port:${match[1]}/${match[2]}/${node.name.text}`
        if (declaredPortIds.has(id)) {
          throw new Error(`Duplicate native port identity ${id}. Each port needs a unique name in this module and direction.`)
        }
        declaredPortIds.add(id)
        const port = addPort(moduleId, match[2]!, node.name.text, source, node)
        const identity = checker.getSymbolAtLocation(node.name)
        if (identity) portSymbols.set(identity, port)
        const shape = checker.getTypeFromTypeNode(contract)
        port.methods = checker.getPropertiesOfType(shape).flatMap((method)=>{
          const declaration = method.valueDeclaration ?? method.getDeclarations()?.[0]
          if (!declaration) { completePortShapes = false; return [] }
          const signatures = checker.getSignaturesOfType(checker.getTypeOfSymbolAtLocation(method,declaration),ts.SignatureKind.Call)
          if (signatures.length !== 1) completePortShapes = false
          const signature = signatures[0]
          if (!signature) return []
          const result = signature.getReturnType()
          const args = checker.getTypeArguments(result as ts.TypeReference)
          const nativeResult = result.getSymbol()?.getName()==="Effect" && args[0] &&
            result.getSymbol()?.declarations?.some(item=>item.getSourceFile().fileName.replaceAll("\\","/").includes("/effect/"))
            ? args[0] : result
          return [{name:method.getName(),
            inputs:signature.getParameters().map(parameter=>describe(moduleId,checker.getTypeOfSymbolAtLocation(parameter,parameter.valueDeclaration??declaration))),
            outputs:(nativeResult.flags & (ts.TypeFlags.Void|ts.TypeFlags.Never))!==0 ? [] : [describe(moduleId,nativeResult)]}]
        })
      }
      if (!found) completePortShapes = false
    }
    const module = /^src\/modules\/([^/]+)\/module\.ts$/.exec(relative)
    if (module && moduleIDs.has("module:"+module[1])) {

      const nativeModuleNamespaces=new Set<ts.Symbol>()
      for (const statement of source.statements) {
        if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier) ||
          statement.moduleSpecifier.text!=="@groot/typescript-runtime" ||
          !statement.importClause?.namedBindings || !ts.isNamedImports(statement.importClause.namedBindings)) continue
        for (const imported of statement.importClause.namedBindings.elements) {
          if ((imported.propertyName??imported.name).text!=="Groot") continue
          const symbol=checker.getSymbolAtLocation(imported.name)
          if (symbol) nativeModuleNamespaces.add(symbol)
        }
      }
      const visit = (node:ts.Node) => {
        if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression) &&
          node.expression.name.text==="module" && ts.isIdentifier(node.expression.expression) &&
          nativeModuleNamespaces.has(checker.getSymbolAtLocation(node.expression.expression)!) &&
          node.arguments[0] && ts.isObjectLiteralExpression(node.arguments[0]))
          declarations.push({source,node:node.arguments[0],moduleId:"module:"+module[1]})
      }
      // A dormant example or nested function cannot change the public boundary.
      for (const statement of source.statements) {
        if (!ts.isVariableStatement(statement) ||
            !statement.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword)) continue
        for (const declaration of statement.declarationList.declarations) {
          if (!declaration.initializer || !ts.isIdentifier(declaration.name)) continue
          visit(unwrap(declaration.initializer))
        }
      }
    }
  }
  let completeModules = modules.every(module =>
    declarations.filter(declaration => declaration.moduleId === module.id).length === 1)
  for (const {node,moduleId} of declarations) {
    const projected=modules.find(module=>module.id===moduleId)!
    if (!ts.isObjectLiteralExpression(node)) continue
    const imports=new Set<string>(),exports=new Set<string>()
    for (const item of node.properties) {
      if (ts.isSpreadAssignment(item) || ts.isComputedPropertyName(item.name)) {
        completeModules = false
        continue
      }
      const key = ts.isIdentifier(item.name) || ts.isStringLiteral(item.name) ? item.name.text : undefined
      if (key !== "imports" && key !== "exports") continue
      const list = ts.isPropertyAssignment(item) && unwrap(item.initializer)
      if (!list || !ts.isArrayLiteralExpression(list)) {
        completeModules = false
        continue
      }
      for (const entry of list.elements) {
        const element = unwrap(entry)
        if (key==="imports") {
          if (ts.isStringLiteral(element)) { imports.add(element.text.startsWith("module:") ? element.text : "module:"+element.text); continue }
          if (!ts.isIdentifier(element)) { completeModules = false; continue }
          let symbol=checker.getSymbolAtLocation(element)
          if (symbol && (symbol.flags&ts.SymbolFlags.Alias)!==0) symbol=checker.getAliasedSymbol(symbol)
          const source=symbol?.getDeclarations()?.[0]?.getSourceFile().fileName
          if (source) {
            const relative=path.relative(root,source).split(path.sep).join("/")
            const match=/^src\/modules\/([^/]+)\/module\.ts$/.exec(relative)
            if (match) { imports.add("module:"+match[1]); continue }
          }
          completeModules = false
          continue
        }
        if (ts.isStringLiteral(element)||ts.isIdentifier(element)) {
          let symbol = ts.isIdentifier(element) ? checker.getSymbolAtLocation(element) : undefined
          if (symbol && (symbol.flags & ts.SymbolFlags.Alias) !== 0) symbol = checker.getAliasedSymbol(symbol)
          const identity = symbol && portSymbols.get(symbol)
          const matched=ports.filter(port=>port.moduleId===moduleId &&
            (ts.isIdentifier(element) ? port === identity :
              port.id===element.text || String(port.id).split("/").at(-1)===element.text))
          if (matched.length===1) {matched[0]!.visibility="exported";exports.add(String(matched[0]!.id)); continue}
        }
        completeModules = false
      }
    }
    projected.imports=[...imports].sort(byText)
    projected.exports=[...exports].sort(byText)
  }
  return {
    modules: completeModules,
    ports: completePortShapes && ports.every(port => Array.isArray(port.methods) && port.methods.length > 0),
  }
}

export function standardWireTypes(moduleId:string, types:Row[]) {
  const scalar=`type:${moduleId.slice(7)}/wire/string`
  const input=`type:${moduleId.slice(7)}/wire/GrootInput`
  const output=`type:${moduleId.slice(7)}/wire/GrootOutput`
  if (!types.some(type=>type.id===scalar)) {
    types.push({id:scalar,moduleId,space:"wire",kind:"scalar",representation:"string",evidence:"native"})
    for (const [id,name] of [[input,"value"],[output,"result"]]) {
      types.push({id,moduleId,space:"wire",kind:"record",fields:[{name,typeId:scalar,optional:false,nullable:false}],evidence:"native"})
    }
  }
  return {inputTypeId:input,outputTypeId:output}
}

function declarationIdentity(declaration: ts.Node): string {
  const names: string[] = []
  for (let node: ts.Node | undefined = declaration; node && !ts.isSourceFile(node); node = node.parent) {
    const name=(node as ts.NamedDeclaration).name
    if (name && (ts.isIdentifier(name) || ts.isStringLiteral(name))) names.unshift(name.text)
  }
  return names.join("/")
}
