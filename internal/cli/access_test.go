package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseHeimdallAccess(t *testing.T) {
	for _, flags := range [][]string{
		{"heimdall", "--json", "--check", "permissions.json"},
		{"heimdall", "--check", "permissions.json", "--json"},
	} {
		options, err := parseAccess(flags)
		if err != nil || options.file != "permissions.json" || !options.json {
			t.Fatalf("options = %+v, %v", options, err)
		}
	}
	for _, flags := range [][]string{
		nil, {"other"}, {"heimdall", "--check"}, {"heimdall", "--check", "--json"},
		{"heimdall", "--json", "--json"}, {"heimdall", "--check", "one", "--check", "two"},
	} {
		if _, err := parseAccess(flags); err == nil {
			t.Fatalf("accepted invalid access flags %q", flags)
		}
	}
}

func TestDecodeAccessOperationsFailsClosed(t *testing.T) {
	for _, invalid := range []string{
		`null`, `{}`, `[null]`, `["operation:a/b","operation:a/b"]`,
		`["operation:a/b","invalid private value"]`, `["operation:a/b"] []`,
	} {
		if _, err := decodeAccessOperations([]byte(invalid)); err == nil || strings.Contains(err.Error(), "private value") {
			t.Fatalf("accepted or exposed invalid evidence: %v", err)
		}
	}
	ids, err := decodeAccessOperations([]byte(`["operation:a/c","operation:a/b"]`))
	if err != nil || !reflect.DeepEqual(ids, []string{"operation:a/b", "operation:a/c"}) {
		t.Fatalf("valid operation inventory = %v, %v", ids, err)
	}
}

func TestHeimdallPermissionFileIsStrictAndReportsWithoutLeaking(t *testing.T) {
	file := filepath.Join(t.TempDir(), "access.json")
	read := func(content string) (map[string]string, error) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return readHeimdallPermissions(file)
	}
	for _, invalid := range []string{
		`{"a":"private-first","a":"private-second"}`,
		`{"a":"private-first","\u0061":"private-second"}`,
		`{"a":"private-first"} {}`, `{"a":null}`, `{"a":17}`, `null`, `[`,
	} {
		if _, err := read(invalid); err == nil || strings.Contains(err.Error(), "private-") {
			t.Fatalf("accepted or exposed invalid permission map: %v", err)
		}
	}
	permissions, err := read(`{"operation:books/preview":"", "__proto__":"a secret permission value", "a private stale key":"also secret"}`)
	if err != nil {
		t.Fatal(err)
	}
	operations := []string{"operation:books/preview", "operation:books/list"}
	report := compareHeimdallPermissions(operations, permissions)
	want := heimdallPermissionReport{Missing: []string{"operation:books/list"}, Invalid: []string{"operation:books/preview"}, StaleCount: 2}
	if !reflect.DeepEqual(report, want) {
		t.Fatalf("permission status = %+v, want %+v", report, want)
	}
	raw, err := json.Marshal(report)
	if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "__proto__") {
		t.Fatalf("permission report leaked an untrusted entry: %v", err)
	}
	if got := compareHeimdallPermissions(operations, map[string]string{
		"operation:books/preview": "books.view_invoice",
		"operation:books/list":    "books.list",
	}); !got.Valid {
		t.Fatalf("accepted map was reported invalid: %+v", got)
	}
}
