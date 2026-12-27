import assert from "node:assert/strict"
import { test } from "node:test"
import { Fault } from "../src/index.ts"
import { Schema } from "effect"
test("catalog exposes declared errors only and never internal causes", () => {
 const errors = Fault.catalog([{ tag: "Invalid", code: "payments.invalid", category: "invalid", message: "Invalid payment", status: 400 }])
 assert.deepEqual(Fault.classify({ _tag: "Invalid", secret: "private" }, errors, ["payments.invalid"]), { code: "payments.invalid", message: "Invalid payment", status: 400, outcome: "rejected" })
 assert.deepEqual(Fault.classify({ _tag: "Invalid", secret: "private" }, errors, []), { code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" })
 assert.throws(() => Fault.catalog([errors[0]!, errors[0]!]), /duplicate/)
})

test("new categories expose only well-typed declared safe details", () => {
 for (const [category, status] of [["not_found",404],["conflict",409],["precondition_failed",412]] as const) {
  const errors = Fault.catalog([{tag:"Limit", code:"payments.limit", category, status, message:"Limit reached", details:{limit:"integer"}}])
  const result = Fault.classify({_tag:"Limit", details:{limit:4}, secret:"private"}, errors, ["payments.limit"])
  assert.deepEqual(JSON.parse(JSON.stringify(result)), {code:"payments.limit", message:"Limit reached", status, outcome:"rejected", details:{limit:4}})
  assert.equal(Fault.classify({_tag:"Limit", details:{limit:4.5}}, errors, ["payments.limit"]).code, "groot.internal")
  assert.equal(Fault.classify({_tag:"Limit", details:{limit:4}}, errors, []).code, "groot.internal")
  assert.equal(Fault.classify({_tag:"Limit"}, errors, ["payments.limit"]).code, "groot.internal")
  assert.equal(Fault.classify({_tag:"Limit",details:null}, errors, ["payments.limit"]).code, "groot.internal")
 }
 assert.throws(() => Fault.catalog([{tag:"Bad", code:"payments.bad", category:"conflict", status:400} as any]))
 assert.throws(() => Fault.catalog([{tag:"Bad", code:"payments.bad", category:"conflict", status:409, message:"Bad", details:{secret:"object"}} as any]))
})

test("detail schemas reject incomplete and unsafe values without leaking them", () => {
 const errors = Fault.catalog([{ tag:"Limit", code:"payments.limit", category:"conflict", status:409, message:"Limit reached", details:{ limit:"integer", reason:"string" } }])
 for (const error of [{_tag:"Limit",details:{limit:2}}, {_tag:"Limit",details:{limit:2,reason:"private\nsecret"}}, {_tag:"Limit",details:{limit:Number.MAX_SAFE_INTEGER+1,reason:"ok"}}, {_tag:"Limit",details:{limit:2,reason:"x".repeat(513)}}]) {
  const result = Fault.classify(error, errors, ["payments.limit"])
  assert.equal(result.code, "groot.internal")
  assert.doesNotMatch(JSON.stringify(result), /private|secret/)
 }
})


test("safe details require explicit own enumerable data properties", () => {
 const errors = Fault.catalog([{tag:"Failure",code:"payments.failure",category:"conflict",status:409,message:"Failed",details:{message:"string"}}])
 const classify = (error: unknown) => Fault.classify(error, errors, ["payments.failure"])
 const internal = Object.assign(new Error("private built-in message"), {_tag:"Failure"})
 assert.equal(classify(internal).code, "groot.internal")
 assert.equal(classify(Object.assign(internal, {details:{message:"safe"}})).details?.message,"safe")
 let read = false
 const getter = Object.defineProperty({}, "message", {enumerable:true,get(){read=true;return "private"}})
 assert.equal(classify({_tag:"Failure",details:getter}).code,"groot.internal")
 assert.equal(read,false)
 assert.equal(classify({_tag:"Failure",details:Object.create({message:"private"})}).code,"groot.internal")
 assert.equal(classify({_tag:"Failure",details:Object.defineProperty({},"message",{value:"private"})}).code,"groot.internal")
 assert.equal(classify({_tag:"Failure",details:{message:"safe",cause:"private"}}).code,"groot.internal")
 const wrapped = Object.defineProperty({_tag:"Failure"},"details",{enumerable:true,get(){read=true;return {message:"private"}}})
 assert.equal(classify(wrapped).code,"groot.internal")
 assert.equal(read,false)
})


test("generated tagged errors can safely declare reserved detail names", () => {
 class Reserved extends Schema.TaggedError<Reserved>()("Reserved", { details: Schema.Struct({ message: Schema.String, cause: Schema.String, stack: Schema.String, name: Schema.String }) }) {}
 const schema = { message:"string", cause:"string", stack:"string", name:"string" } as const
 const catalog = Fault.catalog([{tag:"Reserved",code:"payments.reserved",category:"conflict",status:409,message:"Safe",details:schema}])
 const details = {message:"approved",cause:"none",stack:"none",name:"approved"}
 if (false) {
  // @ts-expect-error Detailed generated failures require their public payload.
  new Reserved({})
 }
 const result = Fault.classify(new Reserved({details}), catalog, ["payments.reserved"])
 assert.deepEqual({...result.details},details)
})
