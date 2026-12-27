import assert from "node:assert/strict"
import * as path from "node:path"
import * as fs from "node:fs"
import * as os from "node:os"
import { test } from "node:test"
import ts from "typescript"
import {
  typedMethod,
  shapeProjection,
  shapeSchema,
  shapeNative,
} from "../src/typed-port.ts"

test("derives Books typed ports without executing source", () => {
  const root = path.resolve(
    import.meta.dirname,
    "../../../examples/books/typescript",
  )
  const config = ts.readConfigFile(
    path.join(root, "tsconfig.json"),
    ts.sys.readFile,
  )
  const parsed = ts.parseJsonConfigFileContent(config.config, ts.sys, root)
  const program = ts.createProgram(parsed.fileNames, parsed.options)
  const derive = (file: string, symbol: string) =>
    typedMethod(
      program,
      path.join(root, `src/modules/invoices/ports/inbound/${file}.ts`),
      symbol,
    )
  const preview = derive("preview", "Preview")
  assert.equal(preview.method, "calculate")
  assert.deepEqual(
    preview.parameters.map((parameter) => parameter.wire),
    ["quantity", "unit_paise"],
  )
  assert.match(shapeSchema(preview.output), /"subtotal": Schema.Finite/)
  assert.match(
    shapeProjection(preview.output, "result"),
    /"total": result.total/,
  )
  const lister = derive("plan-lister", "PlanLister")
  assert.equal(lister.method, "counts")
  assert.deepEqual(lister.parameters, [])
  assert.equal(shapeSchema(lister.output), "Schema.Array(Schema.Finite)")
  const splitter = derive("plan-splitter", "PlanSplitter")
  assert.equal(splitter.method, "split")
  assert.deepEqual(
    splitter.parameters.map((parameter) => parameter.wire),
    ["total", "count"],
  )
})

test("rejects ambiguous and sensitive shapes and projects nested records explicitly", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "groot-port-types-"))
  try {
    fs.symlinkSync(
      path.resolve(import.meta.dirname, "../../../node_modules"),
      path.join(root, "node_modules"),
      "dir",
    )
    const file = path.join(root, "port.ts")
    fs.writeFileSync(
      file,
      `import * as Context from "effect/Context"; import type * as Effect from "effect/Effect";
    export class Nested extends Context.Service<Nested, { inspect(request:{unitPaise:number}): Effect.Effect<{totalPaise:number}> }>()("Nested") {}
    export class Secret extends Context.Service<Secret, { read(): Effect.Effect<{password:string}> }>()("Secret") {}
    export class Multiple extends Context.Service<Multiple, { one(): Effect.Effect<string>; two(): Effect.Effect<string> }>()("Multiple") {}
    export class Optional extends Context.Service<Optional, { read(value?:string): Effect.Effect<string> }>()("Optional") {}
    export class Acronyms extends Context.Service<Acronyms, { read(URLValue:string,customerID:number): Effect.Effect<{URLValue:string;customerID:number}> }>()("Acronyms") {}
    export class Collision extends Context.Service<Collision, { read(URLValue:string,urlValue:string): Effect.Effect<string> }>()("Collision") {}
    export class ApiKey extends Context.Service<ApiKey, { read(apiKey:string): Effect.Effect<string> }>()("ApiKey") {}
    export class AccessKey extends Context.Service<AccessKey, { read(access_key:string): Effect.Effect<string> }>()("AccessKey") {}
    export class Credentials extends Context.Service<Credentials, { read(): Effect.Effect<{privateKey:string; authorization:string; cookie:string; dsn:string; ssn:string}> }>()("Credentials") {}
    type Secret = string
    export class AliasSecret extends Context.Service<AliasSecret, { read(): Effect.Effect<Secret> }>()("AliasSecret") {}
    export class Tagged extends Context.Service<Tagged, { read(): Effect.Effect<{\n/** @sensitive */\ndata:string\n}> }>()("Tagged") {}`,
    )
    const program = ts.createProgram([file], {
      strict: true,
      target: ts.ScriptTarget.ES2022,
      module: ts.ModuleKind.NodeNext,
      moduleResolution: ts.ModuleResolutionKind.NodeNext,
    })
    const method = typedMethod(program, file, "Nested")
    assert.match(shapeSchema(method.parameters[0]!.shape), /unit_paise/)
    assert.match(
      shapeNative(method.parameters[0]!.shape, "input.request"),
      /"unitPaise": input.request.unit_paise/,
    )
    assert.match(
      shapeProjection(method.output, "result"),
      /"total_paise": result.totalPaise/,
    )
    assert.throws(() => typedMethod(program, file, "Secret"), /sensitive/)
    assert.throws(
      () => typedMethod(program, file, "Multiple"),
      /exactly one method/,
    )
    assert.throws(
      () => typedMethod(program, file, "Optional"),
      /optional or variadic/,
    )
    const acronyms = typedMethod(program, file, "Acronyms")
    assert.deepEqual(
      acronyms.parameters.map((parameter) => parameter.wire),
      ["url_value", "customer_id"],
    )
    assert.match(
      shapeProjection(acronyms.output, "result"),
      /"url_value": result.URLValue/,
    )
    assert.throws(() => typedMethod(program, file, "Collision"), /collide/)
    for (const name of [
      "ApiKey",
      "AccessKey",
      "Credentials",
      "AliasSecret",
      "Tagged",
    ])
      assert.throws(() => typedMethod(program, file, name), /sensitive/, name)
  } finally {
    fs.rmSync(root, { recursive: true, force: true })
  }
})
