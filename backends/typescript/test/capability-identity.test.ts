import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import { test } from "node:test"

const scaffold = path.resolve(import.meta.dirname, "../src/scaffold.ts")
test("uses underlying identity only for a true port alias", {timeout:120000}, () => {
 const directory=fs.mkdtempSync(path.join(os.tmpdir(),"groot-capability-"))
 const run=(cwd:string,...args:string[])=>spawnSync(process.execPath,[scaffold,...args],{cwd,encoding:"utf8"})
 try {
  assert.equal(run(directory,"new","demo").status,0); const root=path.join(directory,"demo")
  for (const args of [["service","shipping/quote"],["port","inbound","shipping/narrow","--implementation","Quote"]]) { const result=run(root,"generate",...args); assert.equal(result.status,0,result.stderr) }
  const install=spawnSync("npm",["install","--ignore-scripts"],{cwd:root,encoding:"utf8"}); assert.equal(install.status,0,install.stderr)
  let result=run(root,"generate","http","shipping/check","--uses","Narrow"); assert.equal(result.status,0,result.stderr)
  const composition=path.join(root,"src/bootstrap/composition.generated.ts")
  assert.match(fs.readFileSync(composition,"utf8"),/dependencies: \["operation:shipping\/quote"\]/)
  fs.writeFileSync(path.join(root,"src/modules/shipping/ports/inbound/narrow.ts"),`import * as Context from "effect/Context"; import type * as Effect from "effect/Effect"; export class Narrow extends Context.Service<Narrow, { counts(): Effect.Effect<readonly number[]> }>()("shipping/Narrow") {}`)
  fs.writeFileSync(path.join(root,"src/modules/shipping/app/quote.ts"),`import * as Effect from "effect/Effect"; export const QuoteService=Effect.succeed({ execute:(value:string)=>Effect.succeed(value), counts:()=>Effect.succeed([1,3]) })`)
  fs.writeFileSync(path.join(root,"src/modules/shipping/adapters/inbound/http/check.ts"),`import { Effect, Schema } from "effect"; import type * as Context from "effect/Context"; import type { Narrow } from "../../../ports/inbound/narrow.js"; export const Input=Schema.Struct({}); export const Output=Schema.Struct({counts:Schema.Array(Schema.Int)}); export const declaredErrors=[] as const; export const handle=(narrow:Context.Service.Shape<typeof Narrow>, _input:typeof Input.Type)=>Effect.map(narrow.counts(),counts=>({counts}))`)
  result=run(root,"wire"); assert.equal(result.status,0,result.stderr)
  assert.match(fs.readFileSync(composition,"utf8"),/dependencies: \["operation:shipping\/narrow"\]/)
 } finally { fs.rmSync(directory,{recursive:true,force:true}) }
})
