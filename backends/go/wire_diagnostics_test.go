package golang

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeWirePrivateCycle(t *testing.T) {
	root := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	wire := filepath.Join(root, "wire")
	build := exec.Command("go", "build", "-o", wire, "github.com/goforj/wire/cmd/wire")
	build.Dir = cwd
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Wire: %v\n%s", err, output)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/cycle\n\ngo 1.25\n\nrequire github.com/goforj/wire v1.4.0\n")
	sum, err := os.ReadFile(filepath.Join(cwd, "..", "..", "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	write("go.sum", string(sum))
	write("inject.go", `package cycle
import "github.com/goforj/wire"

type first struct{}
type second struct{}

func newFirst(*second) *first { return nil }
func newSecond(*first) *second { return nil }

func initGraph() *first {
	wire.Build(newFirst, newSecond)
	return nil
}
`)
	command := exec.Command(wire, "gen", ".")
	command.Dir = root
	command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatal("Wire accepted a private constructor cycle")
	}
	diagnostics := wireGraphDiagnostics(root, string(output))
	if len(diagnostics) != 1 || diagnostics[0].Rule != "GRT204" || diagnostics[0].File != "inject.go" || diagnostics[0].Line != 7 || diagnostics[0].Column == 0 || len(diagnostics[0].Chain) != 3 || diagnostics[0].Chain[0] != diagnostics[0].Chain[2] {
		t.Fatalf("invalid cycle diagnostic: %+v\n%s", diagnostics, output)
	}
}

func TestWireBindingDiagnostics(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "cmd/service/wire.go")
	provider := filepath.Join(root, "internal/shipping/app/quote.go")
	output := "wire: " + file + ":19:3: inject initGraph: no provider found for example.com/app.Store\n" +
		"needed by *example.com/app.Quote in provider \"NewQuote\" (" + provider + ":8:4)\n" +
		"needed by *example.com/app.Graph in provider \"NewGraph\" (" + file + ":55:4)\n" +
		"wire: " + file + ":40:5: multiple bindings for example.com/app.Store\n" +
		"current:\n<- provider \"NewStore\" (" + provider + ":1:1)\n" +
		"previous:\n<- provider \"OldStore\" (" + provider + ":9:1)\n"
	rows := wireGraphDiagnostics(root, output)
	if len(rows) != 2 || rows[0].Rule != "GRT202" || rows[0].File != "internal/shipping/app/quote.go" || rows[0].Line != 8 || len(rows[0].Chain) != 3 || !strings.HasSuffix(rows[0].Chain[0], ".Graph") || rows[1].Rule != "GRT203" || len(rows[1].Chain) != 3 {
		t.Fatalf("unexpected diagnostics: %+v", rows)
	}
}
