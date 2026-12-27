package domain

import "errors"

var ErrInvalidLine = errors.New("invalid quantity or price")

type Totals struct {
	Subtotal int64
	Discount int64
	Total    int64
}

func Price(quantity, unitPaise int64) (Totals, error) {
	if quantity < 1 || quantity > 100_000 ||
		unitPaise < 1 || unitPaise > 1_000_000_000 {
		return Totals{}, ErrInvalidLine
	}
	subtotal := quantity * unitPaise
	var discount int64
	if quantity >= 10 {
		discount = subtotal / 20
	}
	return Totals{
		Subtotal: subtotal,
		Discount: discount,
		Total:    subtotal - discount,
	}, nil
}
