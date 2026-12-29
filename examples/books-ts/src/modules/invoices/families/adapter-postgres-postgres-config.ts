import { Config } from "@groot/typescript-runtime"
export const Settings = Config.group("invoices", { InvoicesPostgresDSN: Config.secret("postgres.dsn", { required: true, when: { key: "invoices.catalog.provider", equals: "postgres" } }) })
