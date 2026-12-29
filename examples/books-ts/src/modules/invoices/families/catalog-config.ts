import { Config } from "@groot/typescript-runtime"
export const Settings = Config.group("invoices", { catalogProvider: Config.provider("catalog.provider", { values: ["memory", "postgres"], default: "memory" }) })
