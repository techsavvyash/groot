import { Registrations as Registrations_invoices_mcp } from "../modules/invoices/adapters/inbound/mcp/registrations.js"
import { Registrations as Registrations_invoices_http } from "../modules/invoices/adapters/inbound/http/registrations.js"
import { Groot, Http, Mcp } from "@groot/typescript-runtime"
export const Transports = Groot.transports(Http.transport([...Registrations_invoices_http]), Mcp.transport([...Registrations_invoices_mcp]))
