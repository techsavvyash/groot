// Package irjson checks the serialized form of IR documents before Go's
// JSON decoder can merge keys or replace malformed Unicode.
package irjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxDepth limits physical nesting in serialized documents, independent
// of the number of nodes or references in a type or dependency graph.
const MaxDepth = 256

// Decode accepts one JSON document. dst must be a pointer to a fresh map,
// slice, or plain struct with explicit JSON tags. Dynamic model sections
// are subsequently checked by the version-specific validator.
func Decode(data []byte, dst any) error {
	if !utf8.Valid(data) || !validEscapes(data) {
		return errors.New("invalid Unicode in JSON document")
	}
	shape := json.NewDecoder(bytes.NewReader(data))
	shape.UseNumber()
	if err := check(shape, reflect.TypeOf(dst), 0); err != nil {
		return err
	}
	if _, err := shape.Token(); err != io.EOF {
		return errors.New("expected one JSON document")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return errors.New("invalid JSON document shape")
	}
	return nil
}

func check(decoder *json.Decoder, typ reflect.Type, depth int) error {
	token, err := decoder.Token()
	if err != nil {
		return errors.New("invalid JSON document")
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	if depth >= MaxDepth {
		return errors.New("JSON nesting limit exceeded")
	}
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	var elem reflect.Type
	if typ != nil && (typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map) {
		elem = typ.Elem()
	}
	seen := map[string]bool{}
	for decoder.More() {
		child := elem
		if delim == '{' {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return errors.New("invalid or duplicate JSON object member")
			}
			seen[name] = true
			// DisallowUnknownFields still matches field names case-insensitively.
			if typ != nil && typ.Kind() == reflect.Struct {
				for i := range typ.NumField() {
					field := typ.Field(i)
					tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
					if field.IsExported() && tag != "" && tag != "-" && tag == name {
						child = field.Type
						break
					}
				}
				if child == nil {
					return errors.New("unknown JSON object member")
				}
			}
		}
		if err := check(decoder, child, depth+1); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return errors.New("invalid JSON document")
	}
	return nil
}

// encoding/json silently substitutes U+FFFD for lone UTF-16 surrogates.
// Skip escaped backslashes so a literal "\\ud800" stays legal.
func validEscapes(data []byte) bool {
	for {
		i := bytes.IndexByte(data, '\\')
		if i < 0 {
			return true
		}
		data = data[i+1:]
		if len(data) == 0 {
			return false
		}
		if data[0] != 'u' {
			data = data[1:]
			continue
		}
		if len(data) < 5 {
			return false
		}
		code, err := strconv.ParseUint(string(data[1:5]), 16, 16)
		if err != nil || code >= 0xdc00 && code <= 0xdfff {
			return false
		}
		data = data[5:]
		if code >= 0xd800 && code <= 0xdbff {
			if len(data) < 6 || data[0] != '\\' || data[1] != 'u' {
				return false
			}
			low, err := strconv.ParseUint(string(data[2:6]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			data = data[6:]
		}
	}
}
