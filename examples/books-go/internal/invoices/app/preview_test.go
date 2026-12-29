package app

import (
	"testing"

	"example.com/books-go/internal/invoices/domain"
)

func TestPreview(t *testing.T) {
	want := domain.Totals{Subtotal: 120000, Discount: 6000, Total: 114000}
	got, err := NewPreview().Calculate(12, 10000)
	if err != nil || got != want {
		t.Fatalf("Calculate = %+v, %v; want %+v", got, err, want)
	}
}
