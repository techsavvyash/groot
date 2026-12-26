import * as Context from "effect/Context"
export class PaymentCreator extends Context.Service<PaymentCreator, { create(): void }>()("PaymentCreator") {}
export class PaymentRefunder extends Context.Service<PaymentRefunder, { refund(): void }>()("PaymentRefunder") {}
