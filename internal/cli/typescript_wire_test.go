package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/project"
)

func TestManagedControllersRequireOriginalOwnership(t *testing.T) {
	const handler = "src/modules/invoices/adapters/inbound/http/invoices.controller.ts"
	const other = "src/modules/invoices/adapters/inbound/http/preview.ts"
	const ledger = ".groot-generated.json"
	source := func(value string) filetree.File {
		return filetree.ExistingFile([]byte(value), 0644)
	}
	meta := func(key string, file filetree.File) filetree.File {
		t.Helper()
		data, err := json.Marshal(map[string]string{key: wireDigest(file)})
		if err != nil {
			t.Fatal(err)
		}
		return source(string(data))
	}
	initial, revised := source("export { handle } from './estimate.js'"), source("export {}")
	old := map[string]filetree.File{handler: initial, ledger: meta(handler, initial)}
	candidate := map[string]filetree.File{handler: revised, ledger: meta(handler, revised)}
	assertOnlyController := func() {
		t.Helper()
		if paths, err := managedControllers(old, candidate); err != nil || len(paths) != 1 || paths[0] != handler {
			t.Fatalf("expected one verified controller, got %v, %v", paths, err)
		}
	}
	assertOnlyController()
	delete(old, handler)
	assertOnlyController()
	old[handler] = source("hand edited")
	if _, err := managedControllers(old, candidate); err == nil {
		t.Fatal("accepted replacing a hand-edited controller")
	}
	old[handler] = initial
	candidate[handler] = source("unexpected candidate")
	if _, err := managedControllers(old, candidate); err == nil {
		t.Fatal("accepted an unverified replacement")
	}
	old[ledger] = meta(other, initial)
	if paths, err := managedControllers(old, candidate); err != nil || len(paths) > 0 {
		t.Fatalf("new ledger or ordinary handler expanded allowed writes: %v, %v", paths, err)
	}
}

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

func TestWireStatePreservesUnrelatedOwnership(t *testing.T) {
	sum := wireDigest(filetree.ExistingFile([]byte("[]\n"), 0644))
	state := project.State{Version: 1, Operations: json.RawMessage("[]"), SectionHashes: map[string]string{"operations": sum}, GeneratedFiles: map[string]string{}}
	snapshot := func() map[string]filetree.File {
		file, err := project.StateFile(state)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]filetree.File{filepath.FromSlash(project.StatePath): file}
	}
	before := snapshot()
	if _, err := typeScriptWireChanges(before, snapshot()); err != nil {
		t.Fatal(err)
	}
	state.GeneratedFiles["src/modules/invoices/services.ts"] = sum
	if _, err := typeScriptWireChanges(before, snapshot()); err == nil {
		t.Fatal("acquired unrelated source ownership")
	}
	delete(state.GeneratedFiles, "src/modules/invoices/services.ts")
	state.Families = json.RawMessage("[]")
	state.SectionHashes["families"] = sum
	if _, err := typeScriptWireChanges(before, snapshot()); err == nil {
		t.Fatal("introduced unrelated state")
	}
	before = snapshot()
	state.Families = json.RawMessage("[{}]")
	if _, err := typeScriptWireChanges(before, snapshot()); err == nil {
		t.Fatal("edited family without updating state checksum")
	}
}
