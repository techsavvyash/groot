package app

import "github.com/techsavvyash/groot/examples/books/internal/invoices/domain"

type Preview struct{}

func NewPreview() *Preview { return &Preview{} }

func (*Preview) Calculate(quantity, unitPaise int64) (domain.Totals, error) {
	return domain.Price(quantity, unitPaise)
}
