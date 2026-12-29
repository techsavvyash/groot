package domain

import "testing"

func TestPrice(t *testing.T) {
	for _, tc := range []struct{ qty, unit, want int64 }{
		{9, 10000, 90000},
		{10, 10000, 95000},
		{12, 10000, 114000},
		{11, 101, 1056},
	} {
		got, err := Price(tc.qty, tc.unit)
		if err != nil || got.Total != tc.want {
			t.Fatalf("%+v got %+v, %v", tc, got, err)
		}
	}
	if _, err := Price(0, 10000); err != ErrInvalidLine {
		t.Fatal("expected invalid line")
	}
}
