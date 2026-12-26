import assert from "node:assert/strict"
import { test } from "node:test"
import { Fault } from "../src/index.ts"
test("catalog exposes declared errors only and never internal causes", () => {
 const errors = Fault.catalog([{ tag: "Invalid", code: "payments.invalid", category: "invalid", message: "Invalid payment", status: 400 }])
 assert.deepEqual(Fault.classify({ _tag: "Invalid", secret: "private" }, errors, ["payments.invalid"]), { code: "payments.invalid", message: "Invalid payment", status: 400, outcome: "rejected" })
 assert.deepEqual(Fault.classify({ _tag: "Invalid", secret: "private" }, errors, []), { code: "groot.internal", message: "Internal error", status: 500, outcome: "failed" })
 assert.throws(() => Fault.catalog([errors[0]!, errors[0]!]), /duplicate/)
})
