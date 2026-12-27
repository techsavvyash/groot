import * as fs from "node:fs"
import * as os from "node:os"
import * as path from "node:path"
import assert from "node:assert/strict"
import { test } from "node:test"
import { StaticTransportReader } from "../src/transport-schema.ts"
import { projectTransportSchemas } from "../src/schema-projection.ts"

function fixture(run: (root: string, put: (path: string, data: string) => void) => void) {
  const root=fs.mkdtempSync(path.join(os.tmpdir(),"groot-native-schema-"))
  const put=(relative: string,data: string)=>{
    const file=path.join(root,relative)
    fs.mkdirSync(path.dirname(file),{recursive:true})
    fs.writeFileSync(file,data)
  }
  try {
    put("package.json",'{"type":"module"}')
    run(root,put)
  } finally { fs.rmSync(root,{recursive:true,force:true}) }
}

test("projects independent recursive native schemas and metadata without executing handlers", () => fixture((root,put)=>{
  put("src/modules/shipping/dto.ts",`
import * as Schema from "effect/Schema"
export const Text = Schema.String.pipe(Schema.check(Schema.isMinLength(2)))
export const Item = Schema.Struct({
  value: Text,
  variants: Schema.optionalKey(Schema.Array(Schema.suspend(() => Item))),
  kind: Schema.Literals(["parcel","crate"])
})
throw Error("never execute project schema modules")
`)
  put("src/modules/shipping/adapters/inbound/http/quote.ts",`
import { Schema as S } from "effect"
import { Item as Request, Text } from "../../../dto.js"
export const Input = Request
export const Output = S.Struct({ verdict: S.NullOr(Text), accepted: S.Boolean })
export const Metadata = { method:"POST", path:"/quotes/custom", summary:"Custom quote" } as const
export const handle = () => { throw Error("never run handler") }
`)
  const descriptor=new StaticTransportReader(root).read("shipping","quote","http")
  assert.ok(descriptor?.input)
  assert.equal(descriptor.input.kind,"ref")
  assert.equal(descriptor.metadata.path,"/quotes/custom")
  const definitions=Object.values(descriptor.definitions)
  assert.ok(definitions.some(node => node.kind==="string" && node.checks?.minLength===2))
  const item=definitions.find(node=>node.kind==="record")
  assert.ok(item && item.kind==="record")
  assert.ok(item.fields.find(field=>field.name==="variants")?.optional)
  assert.equal(item.fields.find(field=>field.name==="kind")?.node.kind,"literal")
  const routes:Record<string,unknown>[]=[{id:"route:shipping/quote",moduleId:"module:shipping",operationId:"operation:shipping/quote",method:"POST"}]
  const types:Record<string,unknown>[]=[]
  projectTransportSchemas(root,routes,[],[],[],types)
  assert.deepEqual(routes[0]?.path,{kind:"literal",value:"/quotes/custom"})
  assert.ok(types.some(row=>row.id===routes[0]?.inputTypeId))
  assert.ok(types.some(row=>row.kind==="record" && Array.isArray(row.fields) &&
    row.fields.some(field=>field.name==="verdict" && field.nullable===true)))
}))

test("rejects malformed or unsupported native declarations with stable diagnostics", () => fixture((root,put)=>{
  const file="src/modules/shipping/adapters/inbound/http/quote.ts"
  const input='import {Schema} from "effect"; export const handle=()=>{};'
  for (const [text,message] of [
    ['export let Input=Schema.String; export const Output=Schema.String;', /project-local const/],
    ['export const Input=Schema.Struct({...unknown}); export const Output=Schema.String;', /schema field/],
    ['export const Input=Schema.Number; export const Output=Schema.String; export const Metadata={path:"//outside"};', /invalid static transport metadata/],
    ['export const Input=Schema.Number; export const Output=Schema.String; export const Metadata={path:"/healthz/private"};', /invalid static transport metadata/],
    ['export const Input=Schema.String; export const Output=Schema.String; export const Metadata={declaredErrors:["shipping.bad","shipping.bad"]};', /GRT503 .*distinct literal codes/],
    ['const dynamic=()=>Schema.String;export const Input=dynamic(); export const Output=Schema.String;', /unsupported native Schema constructor/],
    ['export const Input=Schema.String;', /export both/],
  ] as const) {
    put(file,input+text)
    assert.throws(()=>new StaticTransportReader(root).read("shipping","quote","http"),message)
  }
}))

test("rejects native registration collisions after authored path resolution", () => fixture((root,put)=>{
  for(const name of ["quote","preview"])
    put(`src/modules/shipping/adapters/inbound/http/${name}.ts`,`
import {Schema} from "effect"
export const Input=Schema.Struct({value:Schema.String})
export const Output=Schema.String
export const Metadata={path:"/same"}
export function handle(){}
`)
  const routes=["quote","preview"].map(name=>({id:`route:shipping/${name}`,moduleId:"module:shipping",operationId:`operation:shipping/${name}`,method:"POST"}))
  assert.throws(()=>projectTransportSchemas(root,routes,[],[],[],[]),/duplicate native http/)
}))


test("extracts typed contract behavior metadata without executing handlers", () => fixture((root, put) => {
  const file="src/modules/shipping/adapters/inbound/http/quote.ts"
  put(file, `import {Schema} from "effect"; export const Input=Schema.Struct({value:Schema.Int}); export const Output=Schema.String; export const Metadata={method:"POST",path:"/quote",operationId:"quoteOperation",strictInput:true,validationStatus:422} as const; export const handle=()=>{}`)
  const http=new StaticTransportReader(root).read("shipping","quote","http")!
  assert.equal(http.metadata.operationId,"quoteOperation"); assert.equal(http.metadata.strictInput,true); assert.equal(http.metadata.validationStatus,422)
  put("src/modules/shipping/adapters/inbound/mcp/quote.ts", `import {Schema} from "effect"; export const Input=Schema.Struct({value:Schema.Int}); export const Output=Schema.String; export const Metadata={toolName:"quote",readOnly:true,strictInput:true} as const; export const handle=()=>{}`)
  const mcp=new StaticTransportReader(root).read("shipping","quote","mcp")!
  assert.equal(mcp.metadata.readOnly,true); assert.equal(mcp.metadata.strictInput,true)
}))


test("projects array length constraints into wire types", () => fixture((root,put) => {
  put("src/modules/shipping/adapters/inbound/mcp/quote.ts", `import {Schema} from "effect"; export const Input=Schema.Struct({value:Schema.String}); export const Output=Schema.Struct({items:Schema.Array(Schema.Int).check(Schema.isMinLength(1),Schema.isMaxLength(120))}); export const handle=()=>{}`)
  const result=new StaticTransportReader(root).read("shipping","quote","mcp")!
  assert.equal(result.output?.kind,"record")
  if (result.output?.kind !== "record") throw new Error("expected record")
  assert.deepEqual(result.output.fields[0]?.node.checks,{minLength:1,maxLength:120})
}))
