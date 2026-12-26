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

func TestRequestedContractEnvironmentUsesNegotiatedOperation(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js is unavailable")
	}
	root := t.TempDir()
	base := filepath.Join(root, "backends", "typescript", "src")
	if err := os.MkdirAll(base, 0755); err != nil {
		t.Fatal(err)
	}
	script := `const [mode, operation, , environment] = process.argv.slice(2);
const defaultOperations = ["contracts", "contracts-for-environment"];
const response = mode === "handshake"
  ? { protocolVersion: 1, backend: "typescript", backendVersion: "1", runtimeVersion: "1", nodeVersion: "26.0.0", irVersions: ["1.0", "2.0"], operations: defaultOperations }
  : { protocolVersion: 1, operation, payload: JSON.stringify({ operation, environment }) };
console.log(JSON.stringify(response));`
	tool := filepath.Join(base, "protocol-cli.ts")
	if err := os.WriteFile(tool, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := ContractsForEnvironment(root, root, "staging")
	if err != nil || string(result) != `{"operation":"contracts-for-environment","environment":"staging"}` {
		t.Fatalf("environment not forwarded to backend: %s, %v", result, err)
	}
	result, err = ContractsForEnvironment(root, root, "")
	if err != nil || string(result) != `{"operation":"contracts"}` {
		t.Fatalf("default backend operation changed: %s, %v", result, err)
	}
	script = strings.Replace(script, `["contracts", "contracts-for-environment"]`, `["contracts"]`, 1)
	if err := os.WriteFile(tool, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ContractsForEnvironment(root, root, "staging"); err == nil {
		t.Fatal("backend without environment support silently accepted a deployment")
	}
}
