package inbound

import "example.com/books/internal/invoices/domain"

type Preview interface {
	Calculate(quantity, unitPaise int64) (domain.Totals, error)
}
