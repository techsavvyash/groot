import { Module as Module_invoices } from "../modules/invoices/module.js"
import { Groot } from "@groot/typescript-runtime"
import { Transports } from "./transports.js"
export const Application = Groot.application({ name: "books-ts", modules: [Module_invoices], transports: Transports })
