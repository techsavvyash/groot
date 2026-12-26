package check

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestModulePortImports(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	write := func(relative, content string) {
		t.Helper()
		path := filepath.Join(dir, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	const runtime = "github.com/techsavvyash/groot/runtimes/go"
	write("go.mod", fmt.Sprintf("module example.com/shop\n\ngo 1.25.0\n\nrequire %s v0.0.0\n\nreplace %s => %q\n", runtime, runtime, filepath.Join(root, "runtimes/go")))
	write("internal/catalog/ports/inbound/products.go", `package products
type Reader interface{ Read() }
type Private interface{ Write() }
`)
	const catalog = `package catalog
import (
 groot "` + runtime + `"
 "example.com/shop/internal/catalog/ports/inbound"
)
var Module=groot.Module{Name:"catalog", Exports:[]groot.PortRef{groot.Port[products.Reader]()}}
`
	const payments = `package payments
import groot "` + runtime + `"
var Module=groot.Module{Name:"payments", Imports:[]string{"catalog"}}
`
	write("internal/catalog/module.go", catalog)
	write("internal/payments/module.go", payments)
	const app = `package app
import ref "example.com/shop/internal/catalog/ports/inbound"
func Check(value ref.Reader) { value.Read() }
`
	write("internal/payments/app/check.go", app)
	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, output)
	}
	if issues, err := Scan(dir); err != nil || len(issues) != 0 {
		t.Fatalf("declared exported port blocked: %v %v", issues, err)
	}
	write("internal/payments/app/check.go", strings.ReplaceAll(strings.ReplaceAll(app, "ref.Reader", "ref.Private"), "value.Read()", "value.Write()"))
	if issues, err := Scan(dir); err != nil || len(issues) != 1 || issues[0].Rule != "GRT102" || issues[0].Chain[2] != "Private" {
		t.Fatalf("private port not rejected: %v %v", issues, err)
	}
	write("internal/payments/app/check.go", app)
	write("internal/payments/module.go", strings.Replace(payments, ", Imports:[]string{\"catalog\"}", "", 1))
	if issues, err := Scan(dir); err != nil || len(issues) != 1 || issues[0].Rule != "GRT101" {
		t.Fatalf("undeclared module dependency not rejected: %v %v", issues, err)
	}
	write("internal/payments/module.go", payments)
	write("internal/catalog/module.go", strings.Replace(catalog, "Name:\"catalog\"", "Name:\"catalog\", Imports:[]string{\"payments\"}", 1))
	if _, err := Scan(dir); err == nil || !strings.Contains(err.Error(), "module import cycle") {
		t.Fatalf("module import cycle not rejected: %v", err)
	}
}
