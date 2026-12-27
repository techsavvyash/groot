// Package jsonnumber classifies validated JSON number tokens exactly.
package jsonnumber

import (
	"errors"
	"strconv"
	"strings"
)

var ErrFraction = errors.New("fractional JSON number")

// Int64 accepts a syntactically valid JSON number, including exponent notation.
// An integer outside the signed range returns strconv.ErrRange. No allocation
// scales with the exponent, even when it contains thousands of digits.
func Int64(token string) (int64, error) {
	if !strings.ContainsAny(token, ".eE") {
		if n, err := strconv.ParseInt(token, 10, 64); err == nil {
			return n, nil
		}
		return 0, strconv.ErrRange
	}
	coefficient, negative := strings.CutPrefix(token, "-")
	exponent := ""
	if pos := strings.IndexAny(coefficient, "eE"); pos >= 0 {
		coefficient, exponent = coefficient[:pos], coefficient[pos+1:]
	}
	whole, fraction, _ := strings.Cut(coefficient, ".")
	// Walk the significant digits without expanding the decimal.
	digit := func(position int) byte {
		if position < len(whole) {
			return whole[position]
		}
		if position < len(whole)+len(fraction) {
			return fraction[position-len(whole)]
		}
		return '0'
	}
	first, last := -1, -1
	for i := range len(whole) + len(fraction) {
		if digit(i) != '0' {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return 0, nil
	}
	var shift int64
	if exponent != "" {
		// ParseInt saturates on range errors. Either extreme is sufficient
		// to determine the outcome without expanding the coefficient.
		shift, _ = strconv.ParseInt(exponent, 10, 64)
	}
	if shift < int64(last+1-len(whole)) {
		return 0, ErrFraction
	}
	if shift > int64(first-len(whole))+19 {
		return 0, strconv.ErrRange
	}
	var buffer [20]byte
	integer := buffer[:0]
	if negative {
		integer = append(integer, '-')
	}
	for i, end := first, len(whole)+int(shift); i < end; i++ {
		integer = append(integer, digit(i))
	}
	n, err := strconv.ParseInt(string(integer), 10, 64)
	if err != nil {
		return 0, strconv.ErrRange
	}
	return n, nil
}
