package check

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDomainPurityUsesGoObjectIdentity(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "shipping", "domain")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/shipping\n\ngo 1.25.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "clock.go")
	source := `package domain
import output "fmt"
import . "time"
var emit = output.Println
var clock = Now
var _ = output.Sprintf("%s", "pure")
`
	if err := os.WriteFile(path, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	diagnostics, err := Scan(root)
	if err != nil || len(diagnostics) != 2 {
		t.Fatalf("ambient capabilities: %+v, %v", diagnostics, err)
	}
	if err := os.WriteFile(path, []byte(`package domain
import output "fmt"
var _ = output.Sprintf("%s", "pure")
type localClock struct{}
func (localClock) Now() string {return ""}
var _ = localClock{}.Now()
`), 0644); err != nil {
		t.Fatal(err)
	}
	if diagnostics, err := Scan(root); err != nil || len(diagnostics) != 0 {
		t.Fatalf("pure lookalikes: %+v, %v", diagnostics, err)
	}
	if err := os.WriteFile(path, []byte(`package domain
func emit() { print("a"); println("b") }
func shadowed() { println := func(string) {}; println("pure") }
`), 0644); err != nil {
		t.Fatal(err)
	}
	if diagnostics, err := Scan(root); err != nil || len(diagnostics) != 2 ||
		diagnostics[0].Chain[1] != "print" || diagnostics[1].Chain[1] != "println" {
		t.Fatalf("builtin output detection: %+v, %v", diagnostics, err)
	}
}
