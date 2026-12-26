import { Groot } from "@groot/typescript-runtime"
import { PaymentService } from "./service.ts"
import { PaymentCreator, PaymentRefunder } from "./inbound.ts"

export const Payments = Groot.module({
  name: "payments",
  services: Groot.services(Groot.provide(PaymentService).as(PaymentCreator, PaymentRefunder))
})
