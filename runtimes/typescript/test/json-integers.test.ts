import assert from "node:assert/strict"
import { test } from "node:test"
import { Schema } from "effect"
import { integerInput, mcpIntegerGuard } from "../src/json-integers.ts"

test("integer JSON tokens retain exactness before decoding", () => {
  const valid = integerInput(Schema.Struct({
    price: Schema.Int.check(Schema.isGreaterThanOrEqualTo(0)),
    optional: Schema.optionalKey(Schema.Int),
    rate: Schema.Number,
    text: Schema.String,
  }))
  for (const n of ["12", "12.0", "1.2e1", "1200e-2", "-0.00e-9", "0.012E+03", "0.000e-999999999"]) {
    assert.ok(valid('{"price":' + n + '}'), n)
  }
  for (const n of ["12.00000000000000001", "-12.00000000000000001", "0.999999999999999999",
    "1e-500", "12000000000000000001e-18", "1.00000000000000000001e2"]) {
    assert.equal(valid('{"price":' + n + '}'), false, n)
    assert.equal(valid('{"optional":' + n + '}'), false, n)
    assert.equal(valid('{"pr\\u0069ce":' + n + '}'), false, n)
    assert.ok(valid('{"price":1,"rate":' + n + ',"text":"' + n + '","other":{"price":' + n + '}}'), n)
  }
  assert.ok(valid('{"price":1.5}'), "ordinary fractions are left to Schema.Int")
  assert.ok(valid('{"price":1.0e'), "the native decoder handles syntax errors")
})

test("MCP numbers keep their exact source outside the rejected integer field", () => {
  assert.equal(mcpIntegerGuard(new Map([["echo", Schema.Struct({ value: Schema.String })]])), undefined)
  const guard = mcpIntegerGuard(new Map([["estimate", Schema.Struct({ units: Schema.Int, ratio: Schema.Number })]]))
  assert.ok(guard)
  const template = '{"jsonrpc":"2.0","method":"tools/call","id":4503599627370496.5,"params":{"name":"estimate","arguments":{"units":AMOUNT,"ratio":0.999999999999999999,"text":"12.00000000000000001"}}}'
  const frame = (number: string) => template.replace("AMOUNT", number)
  for (const token of ["12.00000000000000001", "0.999999999999999999", "1e-500", "1e500"]) {
    assert.equal(guard(frame(token)), frame("null"))
    assert.equal(guard("[" + frame("1.2e1") + "," + frame(token) + "]"), "[" + frame("1.2e1") + "," + frame("null") + "]")
    for (const value of [
      frame(token).replace("estimate", "unknown"), frame(token).replace("tools/call", "initialize"),
      frame(token).replace("units", "private"), frame(token).slice(0, -1), frame('"' + token + '"'),
    ]) assert.equal(guard(value), value)
  }
  for (const number of ["12.0", "1.2e1", "1.5", "-0", "120e-1", '{"rawJSON":"1e-500"}']) {
    const text = " \t" + frame(number) + " "
    assert.equal(guard(text), text)
  }
})
