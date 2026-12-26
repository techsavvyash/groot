package declarations

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadConfig(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	write := func(name, content string) {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", fmt.Sprintf("module example.com/shop\n\ngo 1.25.0\n\nrequire %s v0.0.0\n\nreplace %s => %q\n", runtimePath, runtimePath, filepath.Join(root, "runtimes/go")))
	const configFile = "internal/payments/config.go"
	const settings = `package payments
import c "` + configPackage + `"
var Config = Group
var Dsn = c.Secret("dsn", c.RequiredWhen(Storage, "postgres"))
var Group = c.Group("payments", Dsn, Storage, Limit, Timeout, c.Bool("refunds", c.Default(false)))
func init() { panic("static inspection must never execute this initializer") }
`
	write(configFile, settings)
	write("internal/payments/keys.go", `package payments
import (
	config "`+configPackage+`"
	"time"
)
const BaseLimit int64 = 50000
var Names = []string{"memory", "postgres"}
var Limit = config.Int64("limit", config.Default(BaseLimit*2), config.Min(1), config.Aliases("maximum", "GROOT_OLD"))
var Storage = config.Provider[any]("storage.provider", Names, config.Default("memory"))
var Timeout = config.Duration("timeout", config.Default(10*time.Second), config.Min(time.Second))
`)
	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, output)
	}
	definitions, err := ReadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 5 || definitions[0].Key != "payments.dsn" || !definitions[0].Sensitive ||
		definitions[0].When.Key != "payments.storage.provider" || definitions[1].Default != int64(100000) ||
		strings.Join(definitions[1].Aliases, ",") != "payments.maximum,GROOT_OLD" ||
		definitions[2].Default != false || definitions[4].Default != "10s" || *definitions[4].Min != 1_000_000_000 {
		t.Fatalf("unexpected static definitions: %+v", definitions)
	}
	const hidden = "test-do-not-print-this-value"
	for _, test := range []struct{ name, settings, message string }{
		{"group is reassigned", settings + "\nfunc change() { Config = Group }\n", "cannot be reassigned"},
		{"selector list is modified", settings + "\nfunc change() { Names[0] = \"other\" }\n", "cannot be reassigned"},
		{"key address taken", settings + "\nvar keyRef = &Limit\n", "cannot be addressed"},
		{"sensitive default", strings.Replace(settings, "c.RequiredWhen(Storage, \"postgres\")", "c.Default(\""+hidden+"\")", 1), "sensitive keys cannot declare a default"},
	} {
		t.Run(test.name, func(t *testing.T) {
			write(configFile, test.settings)
			_, err := ReadConfig(dir)
			if err == nil || !strings.Contains(err.Error(), test.message) || !strings.Contains(err.Error(), configFile+":") {
				t.Fatalf("expected %q with source location, got %v", test.message, err)
			}
			if strings.Contains(err.Error(), hidden) {
				t.Fatal("static error contained a sensitive value")
			}
		})
	}
}

func TestReadRejectsMissingModuleDependencies(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "-mod=readonly")
	write := func(name, content string) {
		t.Helper()
		target := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	write("go.mod", fmt.Sprintf("module example.com/broken\n\ngo 1.25.0\n\nreplace %s => %q\n", runtimePath, filepath.Join(root, "runtimes/go")))
	write("internal/broken/module.go", "package broken\nimport groot "+fmt.Sprintf("%q", runtimePath)+"\nvar Module = groot.Module{Name:\"broken\"}")
	write("internal/broken/config.go", "package broken\nimport c "+fmt.Sprintf("%q", configPackage)+"\nvar Config = c.Group(\"broken\")")
	if modules, err := Read(dir); err == nil || !strings.Contains(err.Error(), "go mod tidy") {
		t.Errorf("Read returned %v and %v, wanted incomplete package error", modules, err)
	}
	if definitions, err := ReadConfig(dir); err == nil || !strings.Contains(err.Error(), "go mod tidy") {
		t.Errorf("ReadConfig returned %v and %v, wanted incomplete package error", definitions, err)
	}
}
