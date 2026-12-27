import { Fault } from "@groot/typescript-runtime"
export const Errors = Fault.catalog([
  { tag: "InvalidLine", code: "invoices.invalid_line", category: "invalid", message: "Invalid quantity or unit price", status: 400 },
  { tag: "PlanUnavailable", code: "invoices.plan_unavailable", category: "invalid", message: "Payment plan unavailable", status: 400 },
  { tag: "PlanStoreUnavailable", code: "invoices.plan_store_unavailable", category: "unavailable", message: "Payment plans temporarily unavailable", status: 503 }
])
