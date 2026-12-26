import ts from "typescript"

type Capability = { name: string; category: "ambient" | "async" | "effect" }

const executors = /^(runPromise|runSync|runFork|runCallback|runPromiseExit|runSyncExit)$/
export function executionCapability(checker: ts.TypeChecker, expression: ts.Expression): Capability | undefined {
  const active = new Set<ts.Symbol>()
  function follow(symbol: ts.Symbol | undefined): Capability | undefined {
    if (!symbol || active.has(symbol)) return undefined
    active.add(symbol)
    try {
      if (symbol.flags & ts.SymbolFlags.Alias) {
        const resolved = follow(checker.getAliasedSymbol(symbol))
        if (resolved) return resolved
        for (const declaration of symbol.getDeclarations() ?? []) {
          if (ts.isImportSpecifier(declaration)) {
            const statement = declaration.parent.parent.parent
            const imported = (declaration.propertyName ?? declaration.name).text
            if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier) &&
              statement.moduleSpecifier.text === "effect/Effect" && executors.test(imported))
              return { name: "Effect." + imported, category: "effect" }
          }
        }
        return undefined
      }
      const name = symbol.getName()
      for (const declaration of symbol.getDeclarations() ?? []) {
        const source = declaration.getSourceFile().fileName.replaceAll("\\", "/")
        if (source.includes("/effect/") && /\/Effect\.d\.[cm]?ts$/.test(source) && executors.test(name))
          return { name: "Effect." + name, category: "effect" }
        if (/\/@types\/node\/(?:process|globals|module)\.d\.ts$/.test(source) && ["getBuiltinModule", "require"].includes(name))
          return { name, category: "ambient" }
        if (/\/lib\.[^/]+\.d\.ts$/.test(source)) {
          const owner = ts.isInterfaceDeclaration(declaration.parent) ? declaration.parent.name.text : ""
          if ((owner === "DateConstructor" || owner === "Performance") && name === "now")
            return { name: owner + ".now", category: "ambient" }
          if (owner === "Math" && name === "random") return { name: "Math.random", category: "ambient" }
          if (owner === "PromiseConstructor" || name === "Promise" || name === "fetch")
            return { name: owner ? "Promise." + name : name, category: "async" }
        }
        if (/\/@types\/node\//.test(source) && name === "fetch")
          return { name, category: "async" }
        if ((ts.isVariableDeclaration(declaration) || ts.isPropertyAssignment(declaration)) && declaration.initializer) {
          const capability = find(declaration.initializer)
          if (capability) return capability
        }
        if (ts.isShorthandPropertyAssignment(declaration)) {
          const capability = follow(checker.getShorthandAssignmentValueSymbol(declaration))
          if (capability) return capability
        }
        if (ts.isBindingElement(declaration)) {
          const property = declaration.propertyName ?? declaration.name
          if (ts.isIdentifier(property) || ts.isStringLiteral(property)) {
            const owner = checker.getTypeAtLocation(declaration.parent)
            const capability = follow(owner.getProperty(property.text))
            if (capability) return capability
          }
        }
      }
      return undefined
    } finally { active.delete(symbol) }
  }
  function effectNamespace(value: ts.Expression, seen = new Set<ts.Symbol>()): boolean {
    if (ts.isParenthesizedExpression(value)) return effectNamespace(value.expression, seen)
    const symbol = checker.getSymbolAtLocation(value)
    if (!symbol || seen.has(symbol)) return false
    seen.add(symbol)
    for (const declaration of symbol.getDeclarations() ?? []) {
      if (ts.isNamespaceImport(declaration)) {
        const statement=declaration.parent.parent
        if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier) &&
          statement.moduleSpecifier.text==="effect/Effect") return true
      }
      if (ts.isImportSpecifier(declaration)) {
        const statement=declaration.parent.parent.parent
        if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier) &&
          statement.moduleSpecifier.text==="effect" && (declaration.propertyName??declaration.name).text==="Effect") return true
      }
      if (ts.isVariableDeclaration(declaration) && declaration.initializer && effectNamespace(declaration.initializer,seen)) return true
    }
    return false
  }
  function find(value: ts.Expression): Capability | undefined {
    if (ts.isParenthesizedExpression(value) || ts.isAsExpression(value) || ts.isNonNullExpression(value) || ts.isSatisfiesExpression(value))
      return find(value.expression)
    if (ts.isPropertyAccessExpression(value)) {
      const resolved=follow(checker.getSymbolAtLocation(value.name))
      if (resolved) return resolved
      if (executors.test(value.name.text) && effectNamespace(value.expression))
        return {name:"Effect."+value.name.text,category:"effect"}
    }
    if (ts.isElementAccessExpression(value) && value.argumentExpression && ts.isStringLiteralLike(value.argumentExpression))
      return follow(checker.getTypeAtLocation(value.expression).getProperty(value.argumentExpression.text))
    if (ts.isCallExpression(value) && ts.isPropertyAccessExpression(value.expression) && value.expression.name.text === "bind")
      return find(value.expression.expression)
    return follow(checker.getSymbolAtLocation(value))
  }
  return find(expression)
}
