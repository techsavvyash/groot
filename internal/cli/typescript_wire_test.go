package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestManagedTypeScriptWirePublishesOnlyValidatedArtifacts(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node is unavailable")
	}
	project, framework := t.TempDir(), t.TempDir()
	write := func(root, name, value string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(project, "src/settings.ts", "original")
	write(project, "src/user.ts", "author source")
	const scaffold = "backends/typescript/src/scaffold.ts"
	const candidate = `import {writeFileSync} from "node:fs";
if (process.argv[2] === "wire") {
  writeFileSync("src/settings.ts", "generated");
}
`
	write(framework, scaffold, candidate+`if (process.argv[2] === "check-wire") process.exit(1);`)
	if err := managedTypeScriptWire(project, framework, "config"); err == nil {
		t.Fatal("wire accepted an invalid candidate")
	}
	assertFile := func(name, expected string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(project, name))
		if err != nil || string(data) != expected {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
	assertFile("src/settings.ts", "original")
	assertFile("src/user.ts", "author source")
	write(framework, scaffold, candidate+`if (process.argv[2] === "wire") writeFileSync("src/user.ts", "unexpected");`)
	if err := managedTypeScriptWire(project, framework, "config"); err == nil {
		t.Fatal("wire accepted a candidate that modified source")
	}
	assertFile("src/settings.ts", "original")
	assertFile("src/user.ts", "author source")
	write(framework, scaffold, candidate)
	if err := managedTypeScriptWire(project, framework, "config"); err != nil {
		t.Fatal(err)
	}
	assertFile("src/settings.ts", "generated")
	assertFile("src/user.ts", "author source")
}
