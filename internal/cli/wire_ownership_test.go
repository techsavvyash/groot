package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWireOwnershipRepairsOnlyMissingOutputs(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "cmd/service"), 0755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	write := func(name, data string) {
		t.Helper()
		if err := root.WriteFile(name, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	const injector = "cmd/service/wire.go"
	const generated = "cmd/service/wire_gen.go"
	write(injector, "original injector")
	write(generated, "original generated source")
	if err := seedWireLedger(dir); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove(generated); err != nil {
		t.Fatal(err)
	}
	files, ledger, err := wireOwnership(root)
	if err != nil || files[generated].Exists() || !files[injector].Exists() {
		t.Fatalf("expected only missing generated output to be repairable, got %v", err)
	}

	write(injector, "handwritten change")
	if _, _, err := wireOwnership(root); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Fatalf("missing output must not permit overwriting another file, got %v", err)
	}

	write(injector, "original injector")
	write(wireLedger, strings.ReplaceAll(string(ledger.Data), generated, "cmd/service/foreign.go"))
	if _, _, err := wireOwnership(root); err == nil || !strings.Contains(err.Error(), "invalid Wire ownership ledger") {
		t.Fatalf("missing output must not conceal an invalid ledger, got %v", err)
	}
}
