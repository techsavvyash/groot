package inbound

type PaymentCreator interface{ Create() }
type PaymentRefunder interface{ Refund() }
