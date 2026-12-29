import * as Context from "effect/Context"
import { Config } from "@groot/typescript-runtime"
import { Settings as InvoicesFamily_Catalog } from "./modules/invoices/families/catalog-config.js"
import { Settings as InvoicesAdapter_Postgres } from "./modules/invoices/families/adapter-postgres-postgres-config.js"
export const Schema = Config.combine(InvoicesFamily_Catalog, InvoicesAdapter_Postgres)

export class Settings extends Context.Service<Settings, Config.ConfigService<typeof Schema.fields>>()("Settings") {}
