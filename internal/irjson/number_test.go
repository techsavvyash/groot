package irjson

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
	"testing"
)

func TestCompareNumbers(t *testing.T) {
	cases := []struct {
		a, b any
		want int
	}{
		{0.1, "0.1", 0}, {"1.0", json.Number("1e0"), 0}, {"-0", int64(0), 0},
		{"9007199254740993.0", int64(9007199254740993), 0}, {"1e1000000000", "9e999999999", 1},
		{"-1e1000000000", "-9e999999999", -1}, {"1e-1000000000", int64(0), 1},
		{"-0.01", "-0.0100001", 1}, {"123.45", "123.45001", -1},
	}
	for _, tc := range cases {
		got, ok := CompareNumbers(tc.a, tc.b)
		if !ok || got != tc.want {
			t.Errorf("CompareNumbers(%v,%v) = %d, %v", tc.a, tc.b, got, ok)
		}
	}
	for _, bad := range []string{"", "NaN", "1/2", "1e", "1.2.3"} {
		if _, ok := CompareNumbers(bad, 0); ok {
			t.Errorf("accepted non-decimal %q", bad)
		}
	}
}

func TestNormalizeNumber(t *testing.T) {
	for token, want := range map[string]any{"1": int64(1), "1.0": int64(1), "1e0": int64(1), "9007199254740993.0": int64(9007199254740993), "0.1": float64(0.1)} {
		got, err := NormalizeNumber(json.Number(token))
		if err != nil || got != want {
			t.Errorf("%s: got %v (%T), %v", token, got, got, err)
		}
	}
	for _, token := range []string{"9223372036854775808", "1.0000000000000001", "1e999", "1e-999"} {
		if _, err := NormalizeNumber(json.Number(token)); err == nil {
			t.Errorf("accepted lossy %s", token)
		}
	}
}

func FuzzCompareNumbers(f *testing.F) {
	f.Add("1e999999999999999999999999", "9e999999999999999999999998")
	f.Add("-0.1", "-0.10000000000000001")
	f.Add("-0", "0")
	f.Add("1e-16", "1.0001e-16")
	f.Add("9007199254740992", "9007199254740993")
	f.Fuzz(func(t *testing.T, a, b string) {
		if len(a) > 4096 || len(b) > 4096 {
			return
		}
		ab, ok := CompareNumbers(a, b)
		ba, reverse := CompareNumbers(b, a)
		if ok != reverse || ok && ab != -ba {
			t.Fatalf("comparison not antisymmetric: %q %q", a, b)
		}
		if ok {
			aa, _ := CompareNumbers(a, a)
			if aa != 0 {
				t.Fatalf("comparison not reflexive: %q", a)
			}
		}
		// Check ordinary decimal comparisons against an independent exact
		// implementation. Bound exponents only for the expanding oracle.
		reference := func(s string) (*big.Rat, bool) {
			if len(s) > 128 || !json.Valid([]byte(s)) {
				return nil, false
			}
			if _, exp, found := strings.Cut(strings.ToLower(s), "e"); found {
				n, err := strconv.Atoi(exp)
				if err != nil || n < -512 || n > 512 {
					return nil, false
				}
			}
			return new(big.Rat).SetString(s)
		}
		x, validA := reference(a)
		y, validB := reference(b)
		if validA && validB && (!ok || ab != x.Cmp(y)) {
			t.Fatalf("wrong comparison for %q and %q: %d, %v", a, b, ab, ok)
		}
	})
}
