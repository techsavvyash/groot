import * as fs from "node:fs"
import * as path from "node:path"
import ts from "typescript"

type FamilyCandidate = {
  name: string
  providerId: string
  constructor: string
  source: { file: string; line: number }
  argument: ts.CallExpression
}

type FamilySite = {
  familyId: string
  moduleId: string
  portIds: string[]
  selectorKey: string
  entries: FamilyCandidate[]
  source: ts.SourceFile
  providersCall: ts.CallExpression
}

/** Read the same static declarations for both the source IR and fixed builds. */
export function readFamilies(
  root: string,
  files: readonly string[],
  modules: readonly string[],
  visitFamily: (site: FamilySite) => void,
): boolean {
  let familyIncomplete = false
  for (const file of [...files].sort()) {
    const source = ts.createSourceFile(
      file,
      fs.readFileSync(file, "utf8"),
      ts.ScriptTarget.Latest,
      true,
    )
    const moduleName = modules
      .find((n) => path.basename(path.dirname(file)) === n)
    if (!moduleName) continue
    const imports = new Map<string, string>()
    let groot = "",
      config = ""
    for (const s of source.statements)
      if (ts.isImportDeclaration(s) && ts.isStringLiteral(s.moduleSpecifier)) {
        const bindings = s.importClause?.namedBindings
        if (bindings && ts.isNamedImports(bindings))
          for (const e of bindings.elements) {
            imports.set(e.name.text, s.moduleSpecifier.text)
            if (
              s.moduleSpecifier.text === "@groot/typescript-runtime" &&
              (e.propertyName?.text ?? e.name.text) === "Groot"
            )
              groot = e.name.text
            if (
              s.moduleSpecifier.text === "@groot/typescript-runtime" &&
              (e.propertyName?.text ?? e.name.text) === "Config"
            )
              config = e.name.text
          }
      }
    function visit(node: ts.Node) {
      if (
        ts.isCallExpression(node) &&
        ts.isPropertyAccessExpression(node.expression) &&
        node.expression.name.text === "select"
      ) {
        const providersCall = node.expression.expression
        if (
          ts.isCallExpression(providersCall) &&
          ts.isPropertyAccessExpression(providersCall.expression) &&
          providersCall.expression.name.text === "providers"
        ) {
          const asCall = providersCall.expression.expression
          if (
            ts.isCallExpression(asCall) &&
            ts.isPropertyAccessExpression(asCall.expression) &&
            asCall.expression.name.text === "as"
          ) {
            const familyCall = asCall.expression.expression
            if (
              ts.isCallExpression(familyCall) &&
              ts.isPropertyAccessExpression(familyCall.expression) &&
              ts.isIdentifier(familyCall.expression.expression) &&
              familyCall.expression.expression.text === groot &&
              familyCall.expression.name.text === "family"
            ) {
              const familyName = familyCall.arguments[0]
              let selector = node.arguments[0]
              if (selector && ts.isIdentifier(selector)) {
                const declaration = source.statements.filter(ts.isVariableStatement).flatMap(s => [...s.declarationList.declarations]).find(d => ts.isIdentifier(d.name) && d.name.text === (selector as ts.Identifier).text)
                selector = declaration?.initializer
              }
              while (selector && (ts.isAsExpression(selector) || ts.isParenthesizedExpression(selector))) selector = selector.expression
              if (
                !familyName ||
                !ts.isStringLiteral(familyName) ||
                !selector ||
                !ts.isCallExpression(selector) ||
                !ts.isPropertyAccessExpression(selector.expression) ||
                !ts.isIdentifier(selector.expression.expression) ||
                selector.expression.expression.text !== config ||
                selector.expression.name.text !== "selector" ||
                !selector.arguments[2] ||
                !ts.isStringLiteral(selector.arguments[2])
              ) {
                familyIncomplete = true
                return
              }
              const familyId = `family:${moduleName}/${familyName.text}`,
                moduleId = `module:${moduleName}`
              const portIds: string[] = []
              for (const port of asCall.arguments) {
                if (!ts.isIdentifier(port)) {
                  familyIncomplete = true
                  return
                }
                const segments = (imports.get(port.text) ?? "").split("/")
                const direction = segments.some(
                  (s) =>
                    s === "inbound" || s === "inbound.ts" || s === "inbound.js",
                )
                  ? "inbound"
                  : segments.some(
                        (s) =>
                          s === "outbound" ||
                          s === "outbound.ts" ||
                          s === "outbound.js",
                      )
                    ? "outbound"
                    : undefined
                if (!direction) {
                  familyIncomplete = true
                  return
                }
                portIds.push(`port:${moduleName}/${direction}/${port.text}`)
              }
              const entries: FamilyCandidate[] = []
              for (const candidate of providersCall.arguments) {
                if (
                  !ts.isCallExpression(candidate) ||
                  !ts.isPropertyAccessExpression(candidate.expression) ||
                  candidate.expression.name.text !== "named" ||
                  !candidate.arguments[0] ||
                  !ts.isStringLiteral(candidate.arguments[0])
                ) {
                  familyIncomplete = true
                  return
                }
                const provide = candidate.expression.expression
                if (
                  !ts.isCallExpression(provide) ||
                  !ts.isPropertyAccessExpression(provide.expression) ||
                  !ts.isIdentifier(provide.expression.expression) ||
                  provide.expression.expression.text !== groot ||
                  provide.expression.name.text !== "provide" ||
                  !provide.arguments[0] ||
                  !ts.isIdentifier(provide.arguments[0])
                ) {
                  familyIncomplete = true
                  return
                }
                const candidateName = candidate.arguments[0].text
                entries.push({
                  argument: candidate,
                  name: candidateName,
                  providerId: `provider:${moduleName}/${familyName.text}/${candidateName}`,
                  constructor: provide.arguments[0].text,
                  source: {
                    file: path.relative(root, file).split(path.sep).join("/"),
                    line:
                      source.getLineAndCharacterOfPosition(provide.getStart())
                        .line + 1,
                  },
                })
              }
              if (
                !portIds.length ||
                !entries.length ||
                new Set(entries.map((e) => e.name)).size !== entries.length ||
                new Set(portIds).size !== portIds.length
              ) {
                familyIncomplete = true
                return
              }
              portIds.sort()
              entries.sort((a, b) =>
                a.name < b.name ? -1 : a.name > b.name ? 1 : 0,
              )
              visitFamily({
                familyId, moduleId, portIds, entries, source, providersCall,
                selectorKey: selector.arguments[2].text,
              })
              return
            }
          }
        }
      }
      ts.forEachChild(node, visit)
    }
    visit(source)
  }
  return !familyIncomplete
}
