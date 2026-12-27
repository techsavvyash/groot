import assert from "node:assert/strict"
import { createHash } from "node:crypto"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"
import ts from "typescript"
import { inspectConfig } from "../src/config-cli.ts"
import { nativeTypes } from "../src/model-types.ts"
import { projectTransportSchemas } from "../src/schema-projection.ts"
import { StaticTransportReader } from "../src/transport-schema.ts"

type Row = Record<string, unknown>

function campaignSetting(name: string, fallback: number, maximum: number): number {
  const text = process.env[name]
  if (text === undefined) return fallback
  const value = Number(text)
  if (!/^\d+$/.test(text) || !Number.isSafeInteger(value) || value < 1 || value > maximum)
    throw new Error(`${name} must be a decimal integer between 1 and ${maximum}`)
  return value
}
const campaignSeed = campaignSetting("GROOT_TS_FUZZ_SEED", 0x6438ab67, 0xffffffff)
const campaignCases = campaignSetting("GROOT_TS_FUZZ_CASES", 64, 1024)

function fixture(run: (root: string, put: (name: string, content: string) => string) => void) {
  const scratch = fs.mkdtempSync(path.join(os.tmpdir(), "groot-ir-mutations-"))
  const root = fs.realpathSync(scratch)
  const put = (name: string, content: string) => {
    const file = path.join(root, name)
    fs.mkdirSync(path.dirname(file), { recursive: true })
    fs.writeFileSync(file, content)
    return file
  }
  try {
    put("package.json", '{"type":"module"}')
    run(root, put)
  } finally {
    fs.rmSync(root, { recursive: true })
  }
}

test(`seeded native schema mutations preserve portable identities, references and literals (seed=${campaignSeed}, cases=${campaignCases})`, () => fixture((root, put) => {
  const schemaPath = "src/modules/shipping/schema.ts"
  const shared = put(schemaPath, `
import * as S from "effect/Schema"
export const $Value = S.Literal("dollar")
export const éValue = S.Literal("accent")
export const Shared = S.Literal("source")
export const Node = S.Struct({
  quantity: S.Int,
  children: S.optionalKey(S.Array(S.suspend(() => Node)))
})
throw Error("static analysis must never execute a project module")
`)
  const other = put("src/modules/shipping/other.ts", `
import * as S from "effect/Schema"
export const Shared = S.Literal("other")
`)
  let seed = campaignSeed
  const next = () => {
    seed ^= seed << 13
    seed ^= seed >>> 17
    seed ^= seed << 5
    return seed >>> 0
  }
  const cases = Array.from({ length: campaignCases }, (_, index) => {
    const transports = next() % 2 ? ["http", "mcp"] as const : ["mcp", "http"] as const
    const number = (next() % 20001) - 10000
    const absolute = Math.abs(number)
    const sign = number < 0 ? "-" : ""
    const token = [`${sign}${absolute}.000`, `${sign}${absolute}00e-2`, `${sign}0x${absolute.toString(16)}`][next() % 3]!
    const label = `quote\u0000"/💳/${next().toString(16)}`
    const optional = next() % 2 === 1
    const name = `case-n${index}`
    const fields = [
      `amount: S.Literal(${token})`,
      `label: S.Literal(${JSON.stringify(label)})`,
      "first: Dollar",
      "second: Accent",
      "source: Source",
      "other: Other",
      `tree: ${optional ? "S.optionalKey(S.NullOr(Node))" : "Node"}`,
    ]
    if (next() % 2) fields.reverse()
    return transports.map(transport => {
      const file = put(`src/modules/shipping/adapters/inbound/${transport}/${name}.ts`, `
import { Schema as S } from "effect"
import { $Value as Dollar, éValue as Accent, Shared as Source, Node } from "../../../schema.js"
import { Shared as Other } from "../../../other.js"
export const Input = S.Struct({${fields.join(",")}})
export const Output = S.Array(Input)
export const Metadata = ${transport === "http" ? `{ method: "POST", path: "/v1/${name}" }` : `{ toolName: "${name}" }`}
export const handle = () => { throw Error("never run handler") }
`)
      return { transport, number, label, optional, name, file }
    })
  }).flat()
  assert.equal(cases.filter(item => item.transport === "http").length, campaignCases)
  assert.equal(cases.filter(item => item.transport === "mcp").length, campaignCases)
  const files = [shared, other, ...cases.map(({ file }) => file)]
  const options: ts.CompilerOptions = { noLib: true, target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.NodeNext }
  const project = (reverse: boolean) => {
    const program = ts.createProgram(reverse ? [...files].reverse() : files, options)
    const routes: Row[] = [], tools: Row[] = [], types: Row[] = []
    for (const item of reverse ? [...cases].reverse() : cases) {
      const rows = item.transport === "http" ? routes : tools
      rows.push({
        id: `${item.transport === "http" ? "route" : "tool"}:shipping/${item.name}`,
        moduleId: "module:shipping", operationId: `operation:shipping/${item.name}`,
      })
    }
    projectTransportSchemas(root, routes, tools, [], [], types, undefined, undefined, program)
    const sorted = (rows: Row[]) => Object.fromEntries(rows.map(row => [String(row.id), row]))
    const all = { registrations: sorted([...routes, ...tools]), types: sorted(types) }
    assert.equal(Object.keys(all.types).length, types.length, "duplicate projected type identity")
    return JSON.parse(JSON.stringify(all)) as typeof all
  }
  const portable = project(false)
  assert.deepEqual(project(true), portable, "compiler root or registration order changed portable evidence")
  const resolve = (id: unknown) => {
    const seen = new Set<unknown>()
    while (true) {
      assert.ok(!seen.has(id), "cycle of transparent references")
      seen.add(id)
      const row = portable.types[String(id)]
      assert.ok(row, `unresolved portable reference ${id}`)
      if (row.kind !== "reference") return row
      id = row.baseTypeId
    }
  }
  const shape = (id: unknown, seen = new Map<unknown, number>()): unknown => {
    const type = resolve(id)
    if (seen.has(type.id)) return { recursive: seen.get(type.id) }
    const visited = new Map(seen).set(type.id, seen.size)
    if (type.kind === "record") return {
      kind: type.kind,
      fields: (type.fields as Row[]).map(field => ({
        name: field.name, optional: field.optional, nullable: field.nullable,
        type: shape(field.typeId, visited),
      })).sort((a, b) => String(a.name).localeCompare(String(b.name))),
    }
    if (type.kind === "list") return { kind: type.kind, element: shape(type.elementTypeId, visited) }
    return { kind: type.kind, values: type.values }
  }
  for (let index = 0; index < campaignCases; index++) {
    const name = `case-n${index}`
    const http = portable.registrations[`route:shipping/${name}`]!
    const mcp = portable.registrations[`tool:shipping/${name}`]!
    assert.deepEqual(shape(http.inputTypeId), shape(mcp.inputTypeId), `seed=${campaignSeed} ${name} input differs by transport`)
    assert.deepEqual(shape(http.outputTypeId), shape(mcp.outputTypeId), `seed=${campaignSeed} ${name} output differs by transport`)
  }
  const hash = createHash("sha256").update(schemaPath + ":Shared").digest("hex").slice(0, 10)
  for (const item of cases) {
    const context = `seed=${campaignSeed} cases=${campaignCases} ${item.transport}/${item.name}`
    const row = portable.registrations[`${item.transport === "http" ? "route" : "tool"}:shipping/${item.name}`]!
    const input = resolve(row.inputTypeId)
    const output = resolve(row.outputTypeId)
    assert.equal(input.kind, "record", context)
    assert.equal(output.kind, "list", context)
    for (const record of [input, resolve(output.elementTypeId)]) {
      const fields = Object.fromEntries((record.fields as Row[]).map(field => [String(field.name), field]))
      for (const [name, expected] of [
        ["amount", item.number], ["label", item.label], ["first", "dollar"], ["second", "accent"],
        ["source", "source"], ["other", "other"],
      ] as const) assert.deepEqual(resolve(fields[name]!.typeId).values, [expected], `${context}.${name}`)
      assert.match(String(resolve(fields.source!.typeId).id), new RegExp(`/definition-Shared-${hash}$`), context)
      const tree = fields.tree!
      assert.equal(tree.optional, item.optional, context)
      assert.equal(tree.nullable, item.optional, context)
      const node = resolve(tree.typeId)
      const children = (node.fields as Row[]).find(field => field.name === "children")!
      assert.equal(children.optional, true, context)
      assert.equal(resolve(resolve(children.typeId).elementTypeId).id, node.id, context)
    }
  }
}))

test("static configuration and transport schemas reject lossy integer tokens", () => fixture((root, put) => {
  const file = "src/modules/shipping/adapters/inbound/http/quote.ts"
  const config = (token: string) => put("src/modules/shipping/config.ts", `
import { Config } from "@groot/typescript-runtime"
export const Settings = Config.group("shipping", { value: Config.int64("value", { default: ${token} }) })
`)
  const handler = (token: string) => put(file, `
import * as S from "effect/Schema"
export const Input = S.Struct({ quantity: S.Literal(${token}) })
export const Output = S.Int
export const handle = () => undefined
`)
  for (const token of ["9007199254740993", "-9007199254740993", "12.00000000000000001", "-12.00000000000000001", "1e-500", "-1e-500"]) {
    config(token)
    assert.throws(() => inspectConfig(root), /expected safe numeric literal/, token)
    handler(token)
    assert.throws(() => new StaticTransportReader(root,
      ts.createProgram([path.join(root, file)], { noLib: true })).read("shipping", "quote", "http"), /portable literal/, token)
  }
  for (const [token, expected] of [
    ["12.0", 12], ["-1.2e1", -12], ["0e-500", 0], ["-0xF", -15],
    ["-9_007_199_254_740_991", -Number.MAX_SAFE_INTEGER],
  ] as const) {
    config(token)
    assert.equal(inspectConfig(root)[0]?.default, expected, token)
  }
}))

test("non-finite and unsafe domain numeric literals are unknown in serialized IR", () => fixture((root, put) => {
  put("node_modules/effect/Context.d.ts", `
export declare const Service: <Self, Shape>() => (id: string) => new () => Shape
`)
  const port = put("src/modules/shipping/ports/inbound/quote.ts", `
import * as Context from "effect/Context"
export class Quote extends Context.Service<Quote, {
  infinite(): 1e999
  unsafe(): 9007199254740993
  negativeUnsafe(): -9007199254740993
  integer(): 1.2e1
  fraction(): 1.25
  actualNull(): null
}>()("Quote") {}
`)
  const program = ts.createProgram([port], {
    noLib: true, strict: true, target: ts.ScriptTarget.ESNext,
    module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler,
  })
  const ports: Row[] = [], types: Row[] = []
  nativeTypes(root, program, ports, [{ id: "module:shipping" }], types)
  const serialized = JSON.parse(JSON.stringify(types)) as Row[]
  const methods = Object.fromEntries((ports[0]?.methods as Row[]).map(method => [
    String(method.name), serialized.find(item => item.id === (method.outputs as string[])[0])!,
  ]))
  for (const name of ["infinite", "unsafe", "negativeUnsafe"]) {
    assert.equal(methods[name]?.kind, "unknown", name)
    assert.equal(methods[name]?.reason, "non-finite or unsafe numeric TypeScript literal", name)
    assert.equal(methods[name]?.values, undefined, name)
  }
  for (const [name, value] of [["integer", 12], ["fraction", 1.25], ["actualNull", null]] as const) {
    assert.equal(methods[name]?.kind, "literal", name)
    assert.deepEqual(methods[name]?.values, [value], name)
  }
}))
