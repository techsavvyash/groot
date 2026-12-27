package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
)

// JSONInt64 is an HTTP DTO field that accepts any JSON number whose exact
// value fits a signed 64-bit integer, including 12.0 and 1.2e1.
type JSONInt64 int64

var errJSONInteger = errors.New("expected a signed 64-bit JSON integer")

func (i *JSONInt64) UnmarshalJSON(data []byte) error {
	data = bytes.Trim(data, " \t\n\r")
	if len(data) == 0 || (data[0] != '-' && (data[0] < '0' || data[0] > '9')) || !json.Valid(data) {
		return errJSONInteger
	}
	if len(data) <= 20 {
		if value, err := strconv.ParseInt(string(data), 10, 64); err == nil {
			*i = JSONInt64(value)
			return nil
		}
	}
	value, err := decimalInteger(data)
	if err != nil {
		return err
	}
	*i = JSONInt64(value)
	return nil
}

// Shift the decimal point over the coefficient's digits using positions,
// rather than a float or an allocation proportional to the exponent.
func decimalInteger(data []byte) (int64, error) {
	negative := data[0] == '-'
	if negative {
		data = data[1:]
	}
	var exponent []byte
	if position := bytes.IndexAny(data, "eE"); position != -1 {
		data, exponent = data[:position], data[position+1:]
	}
	whole, fraction, _ := bytes.Cut(data, []byte("."))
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
	for position := range len(whole) + len(fraction) {
		if digit(position) != '0' {
			if first < 0 {
				first = position
			}
			last = position
		}
	}
	if first < 0 {
		return 0, nil
	}
	shift, err := integerExponent(exponent)
	// Require the new decimal point to follow the last nonzero digit, and
	// reject magnitudes that need more digits than an int64.
	if err != nil || shift < int64(last+1-len(whole)) || shift > int64(first-len(whole))+19 {
		return 0, errJSONInteger
	}
	var buffer [20]byte
	integer := buffer[:0]
	if negative {
		integer = append(integer, '-')
	}
	for position, end := first, len(whole)+int(shift); position < end; position++ {
		integer = append(integer, digit(position))
	}
	value, err := strconv.ParseInt(string(integer), 10, 64)
	if err != nil {
		return 0, errJSONInteger
	}
	return value, nil
}

func integerExponent(exponent []byte) (int64, error) {
	if len(exponent) == 0 {
		return 0, nil
	}
	negative := exponent[0] == '-'
	if negative || exponent[0] == '+' {
		exponent = exponent[1:]
	}
	exponent = bytes.TrimLeft(exponent, "0")
	if len(exponent) == 0 {
		return 0, nil
	}
	if len(exponent) > 19 {
		return 0, errJSONInteger
	}
	value, err := strconv.ParseInt(string(exponent), 10, 64)
	if negative {
		value = -value
	}
	return value, err
}
