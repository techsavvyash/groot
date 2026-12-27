import { Groot } from "@groot/typescript-runtime"
import { Services } from "./services.js"
export const Module = Groot.module({ name: "invoices", services: Services })
