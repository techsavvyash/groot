import * as Context from "effect/Context"
import type { PlanLister } from "./plan-lister.js"
import type { PlanSplitter } from "./plan-splitter.js"
export class Plans extends Context.Service<
  Plans,
  Context.Service.Shape<typeof PlanLister> &
    Context.Service.Shape<typeof PlanSplitter>
>()("invoices/Plans") {}
