import { Groot } from "@groot/typescript-runtime"
import { PlansService } from "./app/plans.js"
import { Plans } from "./ports/inbound/plans.js"
import { PreviewService } from "./app/preview.js"
import { Preview } from "./ports/inbound/preview.js"
import { Config } from "@groot/typescript-runtime"
import { Settings } from "../../settings.js"
import { PlanStore } from "./ports/outbound/plan-store.js"
import { Memory } from "./adapters/outbound/memory.js"
import { Postgres } from "./adapters/outbound/postgres.js"
import { PlanLister } from "./ports/inbound/plan-lister.js"
import { PlanSplitter } from "./ports/inbound/plan-splitter.js"
export const Services = Groot.services(
    Groot.provide(PlansService).as(Plans, PlanLister, PlanSplitter),
    Groot.provide(PreviewService).as(Preview),
    Groot.family("catalog").as(PlanStore).providers(Groot.provide(Memory).named("memory"), Groot.provide(Postgres).named("postgres")).select(Config.selector(Settings, "catalogProvider", "invoices.catalog.provider"))
)
