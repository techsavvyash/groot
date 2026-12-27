package irjson

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClosedObject(t *testing.T) {
	type entry struct {
		ID string `json:"id"`
	}
	type document struct {
		Entries []entry `json:"entries"`
	}
	for _, input := range []string{
		`{"Entries":[]}`,
		`{"entries":[{"ID":"first"}]}`,
		`{"entries":[{"id":"first","id":"last"}]}`,
		`{"entries":[{"id":"first","\u0069d":"last"}]}`,
		`{"entries":[{"id":"first","Id":"last"}]}`,
		`{"entries":[{"id":"\uD800"}]}`,
		`{"entries":[{"id":"\ud83d\u0000"}]}`,
		`{"entries":[{"id":"\udfff"}]}`,
		`{"entries":[{"id":"` + string([]byte{0xff}) + `"}]}`,
		`{"entries":[]} {}`, `{"entries":[]} !`,
	} {
		if err := Decode([]byte(input), new(document)); err == nil {
			t.Fatalf("accepted ambiguous document %q", input)
		}
	}
	var got document
	if err := Decode([]byte(`{"entries":[{"\u0069d":"\uD83D\uDE80\\udfff�"}]}`), &got); err != nil || got.Entries[0].ID != "🚀\\udfff�" {
		t.Fatalf("Unicode did not round trip: %+v, %v", got, err)
	}
}

func TestDepth(t *testing.T) {
	for _, depth := range []int{MaxDepth, MaxDepth + 1, 10000} {
		raw := strings.Repeat("[", depth) + strings.Repeat("]", depth)
		if err := Decode([]byte(raw), new(any)); (err == nil) != (depth <= MaxDepth) {
			t.Fatalf("depth %d: %v", depth, err)
		}
	}
}

func FuzzIRJSON(f *testing.F) {
	for _, seed := range []string{
		`{"x":9007199254740993,"items":[null,"\ud83d\ude80"]}`,
		`{"id":1,"\u0069d":2}`, `{"x":{"a":3,"a":3}}`, `{"x":0}{}`,
		`"\udfff"`, `"\\udfff"`, `""`, `true`, `[[0]]`, "日", "\xff",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > 64<<10 {
			return
		}
		var value any
		if err := Decode(input, &value); err == nil {
			if !utf8.Valid(input) || !json.Valid(input) {
				t.Fatal("accepted invalid JSON")
			}
			wire, err := json.Marshal(value)
			var next any
			if err != nil || Decode(wire, &next) != nil || !reflect.DeepEqual(value, next) {
				t.Fatal("JSON changed across decode/encode/decode")
			}
		}
		// Every valid string must survive as an object key and value, even
		// when it resembles a JSON escape, a delimiter or a surrogate.
		if !utf8.Valid(input) {
			return
		}
		key, _ := json.Marshal(string(input))
		var object map[string]string
		doc := bytes.Join([][]byte{[]byte("{"), key, []byte(":"), key, []byte("}")}, nil)
		if err := Decode(doc, &object); err != nil || len(object) != 1 || object[string(input)] != string(input) {
			t.Fatalf("valid JSON string rejected or altered: %v", err)
		}
		duplicate := bytes.Join([][]byte{doc[:len(doc)-1], []byte(","), key, []byte(":null}")}, nil)
		if err := Decode(duplicate, new(any)); err == nil {
			t.Fatal("duplicate key accepted")
		}
	})
}
