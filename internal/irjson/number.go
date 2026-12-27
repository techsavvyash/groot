package irjson

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// ErrLossyNumber signals that the portable representation would change a value.
var ErrLossyNumber = errors.New("IR number cannot be represented without loss")

var decimalPattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

// IsDecimal recognizes decimal bounds, including scientific notation.
func IsDecimal(text string) bool { return decimalPattern.MatchString(text) }

type decimal struct {
	digits   string
	exponent *big.Int
	negative bool
}

// parseDecimal retains an exponent as an integer rather than expanding it.
func parseDecimal(text string) (decimal, bool) {
	if !IsDecimal(text) {
		return decimal{}, false
	}
	negative := strings.HasPrefix(text, "-")
	text = strings.TrimPrefix(strings.TrimPrefix(text, "-"), "+")
	mantissa, exponentText, hasExponent := strings.Cut(strings.ToLower(text), "e")
	integer, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(integer+fraction, "0")
	if digits == "" {
		return decimal{digits: "0", exponent: new(big.Int)}, true
	}
	exponent := new(big.Int)
	if hasExponent {
		if _, ok := exponent.SetString(exponentText, 10); !ok {
			return decimal{}, false
		}
	}
	exponent.Sub(exponent, big.NewInt(int64(len(fraction))))
	trimmed := strings.TrimRight(digits, "0")
	exponent.Add(exponent, big.NewInt(int64(len(digits)-len(trimmed))))
	return decimal{digits: trimmed, exponent: exponent, negative: negative}, true
}

func numericDecimal(value any) (decimal, bool) {
	switch n := value.(type) {
	case int:
		return parseDecimal(strconv.FormatInt(int64(n), 10))
	case int64:
		return parseDecimal(strconv.FormatInt(n, 10))
	case float64:
		if math.IsInf(n, 0) || math.IsNaN(n) {
			return decimal{}, false
		}
		return parseDecimal(strconv.FormatFloat(n, 'g', -1, 64))
	case json.Number:
		return parseDecimal(string(n))
	case string:
		return parseDecimal(n)
	default:
		return decimal{}, false
	}
}

// CompareNumbers compares exact decimal values without expanding large exponents.
// Float values use their shortest JSON-round-trippable decimal spelling.
func CompareNumbers(a, b any) (int, bool) {
	x, ok := numericDecimal(a)
	if !ok {
		return 0, false
	}
	y, ok := numericDecimal(b)
	if !ok {
		return 0, false
	}
	if x.negative != y.negative {
		if x.negative {
			return -1, true
		}
		return 1, true
	}
	if x.digits == "0" || y.digits == "0" {
		return strings.Compare(x.digits, y.digits), true
	}
	xMagnitude := new(big.Int).Add(x.exponent, big.NewInt(int64(len(x.digits))))
	yMagnitude := new(big.Int).Add(y.exponent, big.NewInt(int64(len(y.digits))))
	result := xMagnitude.Cmp(yMagnitude)
	if result == 0 {
		// Neither mantissa has trailing zeroes. If one is a prefix of
		// the other, the longer one necessarily has a nonzero suffix.
		result = strings.Compare(x.digits, y.digits)
	}
	if x.negative {
		result = -result
	}
	return result, true
}

// NormalizeNumber preserves the JSON value while using the portable int64 or
// float64 representation. Reject values whose decimal form cannot round-trip.
func NormalizeNumber(raw json.Number) (any, error) {
	if n, err := raw.Int64(); err == nil {
		return n, nil
	}
	original, ok := parseDecimal(string(raw))
	if !ok {
		return nil, ErrLossyNumber
	}
	if original.digits == "0" {
		return int64(0), nil
	}
	if original.exponent.IsInt64() && original.exponent.Sign() >= 0 && original.exponent.Int64() <= 18 && len(original.digits)+int(original.exponent.Int64()) <= 19 {
		integer := original.digits + strings.Repeat("0", int(original.exponent.Int64()))
		if original.negative {
			integer = "-" + integer
		}
		if n, err := strconv.ParseInt(integer, 10, 64); err == nil {
			return n, nil
		}
	}
	n, err := raw.Float64()
	if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
		return nil, ErrLossyNumber
	}
	if cmp, ok := CompareNumbers(raw, n); !ok || cmp != 0 {
		return nil, ErrLossyNumber
	}
	return n, nil
}
