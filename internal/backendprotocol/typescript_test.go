package backendprotocol

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckRejectsIncompatibleBackend(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js is unavailable")
	}
	root := t.TempDir()
	base := filepath.Join(root, "backends", "typescript", "src")
	if err := os.MkdirAll(base, 0755); err != nil {
		t.Fatal(err)
	}
	script := `console.log(JSON.stringify({protocolVersion:999,backend:"typescript",backendVersion:"1",runtimeVersion:"1",nodeVersion:"26.0.0",irVersions:["1.0","2.0"],operations:["inspect"]}))`
	if err := os.WriteFile(filepath.Join(base, "protocol-cli.ts"), []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(root); err == nil || !strings.Contains(err.Error(), "incompatible") {
		t.Fatalf("accepted backend version: %v", err)
	}
}
