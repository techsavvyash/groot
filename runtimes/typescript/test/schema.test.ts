import assert from "node:assert/strict"
import { test } from "node:test"
import { Effect, Schema } from "effect"
import { materializeSchema } from "../src/schema.ts"

test("materializes nested typed schema constraints without executing application code", async () => {
  const schema = materializeSchema({ kind: "record", fields: [
    { name: "name", optional: false, node: { kind: "string", checks: { minLength: 2 } } },
    { name: "items", optional: false, node: { kind: "array", element: { kind: "ref", name: "Count" } } },
    { name: "note", optional: true, node: { kind: "nullable", node: { kind: "string" } } },
  ] }, { Count: { kind: "integer", checks: { min: 1, max: 9 } } })
  assert.deepEqual(await Effect.runPromise(Schema.decodeUnknownEffect(schema)({ name: "ok", items: [1, 2] })), { name: "ok", items: [1, 2] })
  await assert.rejects(Effect.runPromise(Schema.decodeUnknownEffect(schema)({ name: "x", items: [0] })))
  assert.throws(() => materializeSchema({ kind: "ref", name: "missing" }), /unknown schema reference/)
})

test("materializes portable array length constraints", async () => {
  const schema = materializeSchema({kind:"array",element:{kind:"integer"},checks:{minLength:1,maxLength:3}})
  assert.deepEqual(await Effect.runPromise(Schema.decodeUnknownEffect(schema)([1,2])),[1,2])
  await assert.rejects(Effect.runPromise(Schema.decodeUnknownEffect(schema)([])))
  await assert.rejects(Effect.runPromise(Schema.decodeUnknownEffect(schema)([1,2,3,4])))
  const json = Schema.toJsonSchemaDocument(schema).schema as {minItems?:number;maxItems?:number}
  assert.equal(json.minItems,1); assert.equal(json.maxItems,3)
})


test("finite numeric DTOs export native JSON number schemas", () => {
 const schema=materializeSchema({kind:"number",finite:true})
 assert.deepEqual(Schema.toJsonSchemaDocument(schema).schema,{type:"number"})
 assert.throws(()=>materializeSchema({kind:"string",finite:true}),/invalid finite/)
})
