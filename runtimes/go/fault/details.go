package fault

import (
	"maps"
	"math"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Details declares the permitted keys and JSON scalar types on a fault.
type Details map[string]string

var detailName = regexp.MustCompile(`^[a-z][A-Za-z0-9_]{0,63}$`)

func ValidDetails(details Details) bool {
	if len(details) > 16 {
		return false
	}
	for key, kind := range details {
		if !detailName.MatchString(key) {
			return false
		}
		switch kind {
		case "string", "boolean", "number", "integer":
		default:
			return false
		}
	}
	return true
}

type detailedError struct {
	cause  error
	values map[string]any
}

func (e *detailedError) Error() string { return e.cause.Error() }
func (e *detailedError) Unwrap() error { return e.cause }

// WithDetails attaches explicitly public values to an error. The operation
// must declare the matching catalog entry, and values must match its schema.
func WithDetails(err error, values map[string]any) error {
	if err == nil || values == nil {
		return err
	}
	return &detailedError{cause: err, values: maps.Clone(values)}
}

func (details Details) validateValues(values map[string]any) (map[string]any, bool) {
	if len(details) != len(values) {
		return nil, false
	}
	result := make(map[string]any, len(details))
	for key, kind := range details {
		value, ok := scalarDetail(kind, values[key])
		if !ok {
			return nil, false
		}
		result[key] = value
	}
	return result, true
}

func scalarDetail(kind string, input any) (any, bool) {
	// Normalize named scalar types to their built-in types. No application
	// marshaler or String method may participate in a public response.
	value := reflect.ValueOf(input)
	switch kind {
	case "string":
		if value.Kind() == reflect.String {
			text := value.String()
			if len(text) <= 512 && utf8.ValidString(text) && strings.IndexFunc(text, func(r rune) bool { return r < 32 || r == 127 }) < 0 {
				return text, true
			}
		}
	case "boolean":
		if value.Kind() == reflect.Bool {
			return value.Bool(), true
		}
	case "number", "integer":
		return numericDetail(kind, value)
	}
	return nil, false
}

func numericDetail(kind string, value reflect.Value) (any, bool) {
	const maxSafeInteger = 1<<53 - 1
	switch value.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := value.Int()
		if -maxSafeInteger <= n && n <= maxSafeInteger {
			return n, true
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n := value.Uint()
		if n <= maxSafeInteger {
			return n, true
		}
	case reflect.Float32, reflect.Float64:
		n := value.Float()
		if kind == "number" && !math.IsInf(n, 0) && !math.IsNaN(n) {
			return n, true
		}
		if kind == "integer" && math.Trunc(n) == n && -maxSafeInteger <= n && n <= maxSafeInteger {
			return int64(n), true
		}
	}
	return nil, false
}
