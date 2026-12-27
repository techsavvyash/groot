import * as Context from "effect/Context"
import { Config } from "@groot/typescript-runtime"

import { Settings as FamilyGroup0 } from "./modules/invoices/families/catalog-config.js"
import { Settings as AdapterGroup0 } from "./modules/invoices/families/adapter-postgres-postgres-config.js"
export const Schema = Config.combine(FamilyGroup0, AdapterGroup0)

export class Settings extends Context.Service<Settings, Config.ConfigService<typeof Schema.fields>>()("Settings") {}
