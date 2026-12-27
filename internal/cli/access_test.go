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

func TestHeimdallManifestPermissionCatalog(t *testing.T) {
	file := filepath.Join(t.TempDir(), "product.json")
	read := func(text string) (map[string]bool, error) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return readPermissionCatalog(file)
	}
	for _, invalid := range []string{
		`{"permissions":["invoice.read"]}`,
		`{"schemaVersion":2,"permissions":["invoice.read"]}`,
		`{"schemaVersion":1,"permissions":[]}`,
		`{"schemaVersion":1,"permissions":["invoice.read","invoice.read"]}`,
		`{"schemaVersion":1,"permissions":["invoice.read"],"permissions":["other"]}`,
		`{"schemaVersion":1,"permissions":["private-value"]}`,
		`{"schemaVersion":1,"permissions":[null]}`,
	} {
		if _, err := read(invalid); err == nil || strings.Contains(err.Error(), "private-value") {
			t.Fatalf("invalid manifest was accepted or disclosed: %v", err)
		}
	}
	if catalog, err := read(`{"schemaVersion":1,"productId":"books","permissions":["invoice.read","invoice.send"]}`); err != nil || len(catalog) != 2 || !catalog["invoice.read"] || !catalog["invoice.send"] {
		t.Fatalf("manifest permission inventory = %v, %v", catalog, err)
	}
	args, err := parseAccess([]string{"heimdall", "--manifest", "manifest.json", "--check", "permissions.json", "--json"})
	if err != nil || args.manifest != "manifest.json" || args.file != "permissions.json" || !args.json {
		t.Fatalf("manifest options = %+v, %v", args, err)
	}
	for _, args := range [][]string{
		{"heimdall", "--manifest", "manifest.json"},
		{"heimdall", "--check", "a", "--manifest", "a", "--manifest", "b"},
		{"heimdall", "--check", "--manifest", "a"},
	} {
		if _, err := parseAccess(args); err == nil {
			t.Fatalf("accepted invalid flags %q", args)
		}
	}
}

func TestCanonicalHeimdallMapIsOptInAndConfined(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, lang := range []string{"go", "typescript"} {
		path := heimdallMapPath(lang)
		if err := checkHeimdallMap(path); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{"private-value":null}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkHeimdallMap(path); err == nil || strings.Contains(err.Error(), "private-value") {
			t.Fatalf("error on invalid map: %v", err)
		}
		if err := os.Rename(path, path+".elsewhere"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Base(path)+".elsewhere", path); err != nil {
			t.Skip(err)
		}
		if err := checkHeimdallMap(path); err == nil || !strings.Contains(err.Error(), "regular") {
			t.Fatalf("expected non-regular map rejection, got %v", err)
		}
	}
}

func TestPublicOperationIsExplicitAndCannotCollideWithManifestPermission(t *testing.T) {
	const id = "operation:books/preview"
	for grant, valid := range map[string]bool{"@public": true, "public": true, "@Public": false, "*": false, "": false, " @public": false, "@public.read": false} {
		report := compareHeimdallPermissions([]string{id}, map[string]string{id: grant})
		if report.Valid != valid {
			t.Errorf("grant %q, report %+v", grant, report)
		}
	}
	if validPermission("@public") || !validPermission("public") {
		t.Fatal("exemption changed the manifest vocabulary")
	}
}
