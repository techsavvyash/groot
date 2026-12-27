package httpx

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/techsavvyash/groot/runtimes/go/internal/jsonnumber"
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
	value, err := jsonnumber.Int64(string(data))
	if err != nil {
		return errJSONInteger
	}
	*i = JSONInt64(value)
	return nil
}
