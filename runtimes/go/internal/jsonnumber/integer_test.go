package jsonnumber

import (
	"math/big"
	"strconv"
	"strings"
	"testing"
)

func TestInt64MatchesExactFractions(t *testing.T) {
	for _, prefix := range []string{"", "-"} {
		for _, coefficient := range []string{"0", "0.0", "1", "12.0", "0.001", "9007199254740993.0", "0.999999999999999999", "9223372036854775808", "12.00000000000000001"} {
			for shift := -24; shift <= 24; shift++ {
				token := prefix + coefficient + "e" + strconv.Itoa(shift)
				want, ok := new(big.Rat).SetString(token)
				if !ok {
					t.Fatal(token)
				}
				value, err := Int64(token)
				switch {
				case !want.IsInt():
					if err != ErrFraction {
						t.Fatalf("%s: expected fraction, got %d, %v", token, value, err)
					}
				case !want.Num().IsInt64():
					if err != strconv.ErrRange {
						t.Fatalf("%s: expected range error, got %d, %v", token, value, err)
					}
				case err != nil || value != want.Num().Int64():
					t.Fatalf("%s: got %d, %v instead of %s", token, value, err, want)
				}
			}
		}
	}
}

func TestExtremeExponentKeepsSign(t *testing.T) {
	for token, want := range map[string]error{
		"1e-" + strings.Repeat("9", 4096): ErrFraction,
		"1e+" + strings.Repeat("9", 4096): strconv.ErrRange,
		"0e-" + strings.Repeat("9", 4096): nil,
	} {
		if _, err := Int64(token); err != want {
			t.Errorf("integer classification returned %v, want %v", err, want)
		}
	}
}
