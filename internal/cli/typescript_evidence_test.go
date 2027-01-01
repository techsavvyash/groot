package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestTypeScriptCheckReusesAuthoredNativeEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, authored, architecture, graph, expectedRule string
		calls                                             []string
	}{
		{"valid authored project", "version: 2\n", "[]", "[]", "", []string{"config", "model", "check", "check-wire", "typecheck"}},
		{"native architecture priority", "version: 2\n", `[{"rule":"GRT101","remediation":"use a port"}]`, evidenceGraphError, "GRT101", []string{"config", "model", "check"}},
		{"native graph diagnostics", "version: 2\n", "[]", evidenceGraphError, "GRT202", []string{"config", "model", "check"}},
		{"malformed authored files", "version: 1\n", "[]", "[]", "GRT301", []string{"config", "model"}},
		{"without authored data", "", "[]", "[]", "", []string{"check", "model", "check-wire", "typecheck"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := startTypeScriptEvidenceFixture(t, tc.authored)
			fixture.response(t, "check", tc.architecture)
			fixture.response(t, "model", evidenceModel(tc.graph))
			output, err := runEvidenceCommand(t, "check", "--json")
			if (err == nil) != (tc.expectedRule == "") {
				t.Fatalf("check returned %v: %s", err, output)
			}
			var diagnostics []typeScriptDiagnostic
			if err := json.Unmarshal(output, &diagnostics); err != nil {
				t.Fatalf("invalid check JSON: %v (%q)", err, output)
			}
			if tc.expectedRule == "" {
				if strings.TrimSpace(string(output)) != "[]" {
					t.Fatalf("unexpected successful check shape: %s", output)
				}
			} else if len(diagnostics) != 1 || diagnostics[0].Rule != tc.expectedRule {
				t.Fatalf("unexpected diagnostics: %+v", diagnostics)
			}
			if tc.expectedRule == "GRT202" {
				want := typeScriptDiagnostic{
					Rule: "GRT202", File: "src/modules/shop/module.ts", Line: 4, Column: 2,
					Chain: []string{"port:shop/outbound/Store"}, Message: "Missing port",
					Remediation: ruleGuidance["GRT202"][1],
				}
				expect, _ := json.Marshal(want)
				got, _ := json.Marshal(diagnostics[0])
				if string(got) != string(expect) {
					t.Fatalf("native diagnostic changed: %s", got)
				}
			}
			fixture.expectCalls(t, tc.calls...)
		})
	}
}

func TestTypeScriptSelectedLaunchReusesTheFullAuthoredModel(t *testing.T) {
	fixture := startTypeScriptEvidenceFixture(t, "version: 2\n")
	fixture.response(t, "model", evidenceModel("[]"))
	t.Setenv("GROOT_TEST_EVIDENCE_TYPECHECK_FAIL", "1")
	_, err := runEvidenceCommand(t, "run", "--transport", "mcp")
	if err == nil || !strings.Contains(err.Error(), "requested transport is missing") {
		t.Fatalf("unexpected launch result: %v", err)
	}
	fixture.expectCalls(t, "config", "model")
	fixture.resetCalls(t)
	_, err = runEvidenceCommand(t, "run", "--transport", "http")
	if err == nil || !strings.Contains(err.Error(), "groot checks failed") {
		t.Fatalf("native typecheck did not gate launch: %v", err)
	}
	fixture.expectCalls(t, "config", "model", "check", "check-wire", "typecheck")
}

func TestTypeScriptCheckKeepsTheTrackedContractGate(t *testing.T) {
	fixture := startTypeScriptEvidenceFixture(t, "version: 2\n")
	fixture.response(t, "model", evidenceModel("[]"))
	fixture.response(t, "contracts", `{"openapi":{"openapi":"3.1.0","paths":{}},"tools":{"tools":[]}}`)
	writeDevFixture(t, ".", "api/openapi.json", "{}")
	output, err := runEvidenceCommand(t, "check", "--json")
	if err == nil || !strings.Contains(err.Error(), "api/openapi.json is missing or stale") ||
		!strings.Contains(string(output), `"rule": "GRT401"`) {
		t.Fatalf("tracked contracts did not gate the check: %v (%s)", err, output)
	}
	fixture.expectCalls(t, "config", "model", "contracts")
}

func reviewedFixture(t *testing.T, authored string) typeScriptEvidenceFixture {
	t.Helper()
	f := startTypeScriptEvidenceFixture(t, authored)
	writeDevFixture(t, ".", "api/openapi.json", "{\n  \"openapi\": \"3.1.0\",\n  \"paths\": {}\n}\n")
	writeDevFixture(t, ".", "api/mcp.json", "{\n  \"tools\": []\n}\n")
	return f
}

func reviewPayload(architecture, graph string) string {
	return `{"model":` + evidenceModel(graph) + `,"diagnostics":` + architecture +
		`,"contracts":{"openapi":{"openapi":"3.1.0","paths":{}},"tools":{"tools":[]}},"wiringChecked":true}`
}

func TestTrackedTypeScriptReviewPreservesChecks(t *testing.T) {
	for _, tc := range []struct {
		name, authored, architecture, graph, rule string
		calls                                     []string
	}{
		{"authored", "version: 2\n", "[]", "[]", "", []string{"review-contracts", "config", "typecheck"}},
		{"no authored model", "", "[]", "[]", "", []string{"review-contracts", "typecheck"}},
		{"forbidden dependency", "version: 2\n", `[{"rule":"GRT101","remediation":"use a port"}]`, evidenceGraphError, "GRT101", []string{"review-contracts", "config"}},
		{"missing port", "version: 2\n", "[]", evidenceGraphError, "GRT202", []string{"review-contracts", "config"}},
		{"authored model takes priority", "version: 1\n", "[]", "[]", "GRT301", []string{"review-contracts", "config"}},
		{"contract drift", "version: 2\n", "[]", "[]", "GRT401", []string{"review-contracts", "config"}},
		{"npm typecheck", "", "[]", "[]", "GRT100", []string{"review-contracts", "typecheck"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := reviewedFixture(t, tc.authored)
			f.response(t, "review-contracts", reviewPayload(tc.architecture, tc.graph))
			if tc.rule == "GRT401" || tc.rule == "GRT301" {
				writeDevFixture(t, ".", "api/mcp.json", "{}\n")
			}
			if tc.rule == "GRT100" {
				t.Setenv("GROOT_TEST_EVIDENCE_TYPECHECK_FAIL", "1")
			}
			out, err := runEvidenceCommand(t, "check", "--json")
			var diagnostics []typeScriptDiagnostic
			if json.Unmarshal(out, &diagnostics) != nil || diagnostics == nil ||
				(err == nil) != (tc.rule == "") ||
				(tc.rule == "" && len(diagnostics) != 0) ||
				(tc.rule != "" && (len(diagnostics) != 1 || diagnostics[0].Rule != tc.rule)) {
				t.Fatalf("expected rule %q, got %q: %v", tc.rule, out, err)
			}
			f.expectCalls(t, tc.calls...)
		})
	}
}

func TestTypeScriptReviewRejectsIncompleteEvidence(t *testing.T) {
	f := reviewedFixture(t, "")
	for _, payload := range []string{
		strings.Replace(reviewPayload("[]", "[]"), `"wiringChecked":true`, `"wiringChecked":false`, 1),
		reviewPayload("null", "[]"),
		strings.Replace(reviewPayload("[]", "[]"), evidenceModel("[]"), "{}", 1),
		strings.Replace(reviewPayload("[]", "[]"), `"tools":[]`, `"tools":null`, 1),
	} {
		f.response(t, "review-contracts", payload)
		out, err := runEvidenceCommand(t, "check", "--json")
		if err == nil || !strings.Contains(string(out), `"rule": "GRT401"`) {
			t.Fatalf("accepted incomplete review: %q, %v", out, err)
		}
		f.expectCalls(t, "review-contracts")
		f.resetCalls(t)
	}
}

func TestTypeScriptModelRejectsConflictingIdentity(t *testing.T) {
	for _, header := range []string{`"irVersion":"1.0"`, `"name":"other"`, `"language":"go"`} {
		malformed := "{" + header + "," + evidenceModel("[]")[1:]
		t.Run("standalone/"+header, func(t *testing.T) {
			f := startTypeScriptEvidenceFixture(t, "")
			f.response(t, "model", malformed)
			out, err := runEvidenceCommand(t, "check", "--json")
			if err == nil || !strings.Contains(string(out), "conflicting") {
				t.Fatalf("check accepted foreign evidence: %s, %v", out, err)
			}
			f.expectCalls(t, "check", "model")
			out, err = runEvidenceCommand(t, "inspect", "--full", "--json")
			if err == nil || !strings.Contains(err.Error(), "conflicting") || len(out) != 0 {
				t.Fatalf("inspect relabeled foreign evidence: %s, %v", out, err)
			}
		})
		t.Run("tracked/"+header, func(t *testing.T) {
			f := reviewedFixture(t, "")
			f.response(t, "review-contracts", strings.Replace(reviewPayload("[]", "[]"), evidenceModel("[]"), malformed, 1))
			out, err := runEvidenceCommand(t, "check", "--json")
			if err == nil || !strings.Contains(string(out), "conflicting") {
				t.Fatalf("review accepted foreign evidence: %s, %v", out, err)
			}
			f.expectCalls(t, "review-contracts")
		})
	}
}

func TestStandaloneTypeScriptContractRejectsAmbiguousPayload(t *testing.T) {
	f := startTypeScriptEvidenceFixture(t, "")
	for _, payload := range []string{
		`{"openapi":{"openapi":"3.0.0","paths":{}},"tools":{"tools":null,"tools":[]}}`,
		`{"openapi":{"openapi":"3.0.0","paths":{}},"Tools":{"tools":[]}}`,
	} {
		f.response(t, "contracts", payload)
		if out, err := runEvidenceCommand(t, "openapi", "--json"); err == nil || len(out) != 0 {
			t.Fatalf("ambiguous contract export: %s, %v", out, err)
		}
	}
}

func TestTypeScriptCheckRejectsMalformedDiagnostics(t *testing.T) {
	for _, bad := range []string{
		`null`, `[null]`, `[{"rule":"groot.graph.cycle","message":"cycle","severity":"error","Severity":"info"}]`,
		`[{"rule":"groot.graph.cycle","message":"cycle","severity":"unknown"}]`,
	} {
		t.Run(bad, func(t *testing.T) {
			f := startTypeScriptEvidenceFixture(t, "")
			f.response(t, "model", evidenceModel(bad))
			out, err := runEvidenceCommand(t, "check", "--json")
			if err == nil {
				t.Fatalf("check accepted invalid graph diagnostics: %s", out)
			}
			f.expectCalls(t, "check", "model")
		})
	}
}

func TestTypeScriptScriptCannotInvalidateReview(t *testing.T) {
	for _, tc := range []struct {
		command, script, input, rule string
	}{
		{"check", "typecheck", "contract", "GRT401"},
		{"check", "typecheck", "addition", "GRT100"},
		{"check", "typecheck", "1", "GRT301"},
		{"check", "typecheck", "output", ""},
		{"build", "typecheck", "contract", "GRT401"},
		{"run", "typecheck", "contract", "GRT401"},
		{"run", "build", "contract", "GRT401"},
	} {
		t.Run(tc.command+"/"+tc.script+"/"+tc.input, func(t *testing.T) {
			f := reviewedFixture(t, "version: 2\n")
			f.response(t, "review-contracts", reviewPayload("[]", "[]"))
			f.response(t, "model", evidenceModel("[]"))
			t.Setenv("GROOT_TEST_EVIDENCE_"+strings.ToUpper(tc.script)+"_WRITE", tc.input)
			args := []string{tc.command}
			if tc.command == "check" {
				args = append(args, "--json")
			}
			out, err := runEvidenceCommand(t, args...)
			if tc.rule == "" {
				if err != nil || strings.TrimSpace(string(out)) != "[]" {
					t.Fatalf("ignored output blocked the check: %s, %v", out, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.script+" changed a checked input") {
				t.Fatalf("a script invalidated the review: %s, %v", out, err)
			}
			if tc.command == "check" {
				var rows []typeScriptDiagnostic
				if json.Unmarshal(out, &rows) != nil || len(rows) != 1 || rows[0].Rule != tc.rule || rows[0].File == "" {
					t.Fatalf("wanted a located %s error: %s", tc.rule, out)
				}
			} else if len(out) != 0 {
				t.Fatalf("unexpected output on the service stream: %s", out)
			}
			if tc.script == "build" {
				f.expectCalls(t, "review-contracts", "config", "typecheck", "build")
			}
		})
	}
}

func TestScriptChecksContentAndExcludesDeploymentSettings(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("GROOT_CONFIG_DIRECTORY", "src/domain")
	writeDevFixture(t, ".", "groot.yaml", "version: 1\nname: books\nlanguage: typescript\n")
	writeDevFixture(t, ".", "src/domain/price.ts", "total / 20")
	writeDevFixture(t, ".", "migrations/001.sql", "select 1")
	if err := guardTypeScriptScript("typecheck", func() error {
		writeDevFixture(t, ".", "src/domain/local.yaml", "override")
		writeDevFixture(t, ".", ".env", "secret")
		writeDevFixture(t, ".", "node_modules/tool/index.js", "installed")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"src/domain/price.ts", "migrations/001.sql"} {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		err = guardTypeScriptScript("build", func() error {
			writeDevFixture(t, ".", file, strings.Repeat("x", int(info.Size())))
			return os.Chtimes(file, info.ModTime(), info.ModTime())
		})
		if err == nil || !strings.Contains(err.Error(), "build changed a checked input: "+file) {
			t.Fatalf("unchanged timestamps obscured an edit to %s: %v", file, err)
		}
	}
}

func TestTypeScriptStdioDevReadsFreshEvidenceAfterWiring(t *testing.T) {
	fixture := startTypeScriptEvidenceFixture(t, "version: 2\n")
	fixture.response(t, "model", evidenceModel("[]"))
	fixture.response(t, "model-wired", evidenceModel(evidenceGraphError))
	_, err := runEvidenceCommand(t, "dev")
	if err == nil || !strings.Contains(err.Error(), "groot checks failed") {
		t.Fatalf("fresh post-wire graph error did not gate startup: %v", err)
	}
	fixture.expectCalls(t, "config", "model", "wire", "check-wire", "config", "model", "check", "model")
}

func TestTypeScriptWireCanRepairBeforeValidatingAuthoredFacts(t *testing.T) {
	fixture := startTypeScriptEvidenceFixture(t, "version: 2\n")
	// There is no native operation inventory until after settings wiring.
	fixture.response(t, "model", `{"modules":"missing generated composition"}`)
	fixture.response(t, "model-wired", evidenceModel("[]"))
	_, err := runEvidenceCommand(t, "wire")
	if err != nil {
		t.Fatalf("pre-repair model blocked wiring: %v", err)
	}
	fixture.expectCalls(t, "wire", "check-wire", "config", "model")
}

func TestTypeScriptDoctorReadsFreshAuthoredFactsAfterTypecheck(t *testing.T) {
	fixture := startTypeScriptEvidenceFixture(t, "version: 2\n")
	fixture.response(t, "model", evidenceModel("[]"))
	t.Setenv("GROOT_TEST_EVIDENCE_TYPECHECK_WRITE", "1")
	writeDevFixture(t, filepath.Join(fixture.dir, "framework"), "runtimes/typescript/dist/index.js", "export {};")
	writeDevFixture(t, ".", "node_modules/@groot/typescript-runtime/dist/index.js", "export {};")
	writeDevFixture(t, ".", "node_modules/@groot/typescript-runtime/package.json", `{"version":"test"}`)
	_, err := runEvidenceCommand(t, "doctor", "--json")
	if err == nil || !strings.Contains(err.Error(), "authored model version must be 2") {
		t.Fatalf("doctor failed to validate the updated authored model: %v", err)
	}
	fixture.expectCalls(t, "check", "model", "check-wire", "typecheck", "config", "model")
}

const evidenceGraphError = `[{"rule":"groot.binding.unresolved","severity":"error","entityId":"port:shop/outbound/Store","message":"Missing port","source":{"file":"src/modules/shop/module.ts","line":4,"column":2}}]`

func evidenceModel(diagnostics string) string {
	return `{"modules":[{"id":"module:shop","imports":[],"exports":[],"evidence":"native"}],"hosts":[{"id":"host:http","transport":"http","enabled":true}],"diagnostics":` + diagnostics + "}"
}

type typeScriptEvidenceFixture struct{ dir, trace string }

func startTypeScriptEvidenceFixture(t *testing.T, authored string) typeScriptEvidenceFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires shell fixtures")
	}
	t.Setenv("GROOT_MCP_STDIO", "true")
	t.Setenv("GROOT_HTTP_ENABLED", "true")
	t.Setenv("GROOT_MCP_ENABLED", "true")
	t.Setenv("GROOT_TEST_EVIDENCE_TYPECHECK_FAIL", "")
	t.Setenv("GROOT_TEST_EVIDENCE_TYPECHECK_WRITE", "")
	t.Setenv("GROOT_TEST_EVIDENCE_BUILD_WRITE", "")
	dir := t.TempDir()
	project := filepath.Join(dir, "project")
	framework := filepath.Join(dir, "framework")
	bin := filepath.Join(dir, "bin")
	writeDevFixture(t, framework, "backends/typescript/src/scaffold.ts", "")
	writeDevFixture(t, project, "groot.yaml", "version: 1\nname: shop\nlanguage: typescript\n")
	writeDevFixture(t, project, "package.json", "{}\n")
	if authored != "" {
		writeDevFixture(t, project, "src/modules/shop/groot.model.yaml", authored)
	}
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	fixture := typeScriptEvidenceFixture{dir, filepath.Join(dir, "calls")}
	t.Setenv("GROOT_FRAMEWORK", framework)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GROOT_TEST_EVIDENCE", dir)
	for name, data := range map[string]string{
		"node": `#!/bin/sh
set -eu
case "$2" in
  handshake)
    review=
    if [ -f "$GROOT_TEST_EVIDENCE/review-contracts.json" ]; then review=',"review-contracts"'; fi
    printf '{"protocolVersion":1,"backend":"typescript","backendVersion":"test","runtimeVersion":"test","nodeVersion":"22.19.0","irVersions":["1.0","2.0"],"operations":["model","check","config","contracts"%s]}\n' "$review" ;;
  request)
    printf '%s\n' "$3" >> "$GROOT_TEST_EVIDENCE/calls"
    if [ "$3" = model ] && [ -f "$4/.groot/state.json" ]; then
      cat "$GROOT_TEST_EVIDENCE/model-wired.json"
    else
      cat "$GROOT_TEST_EVIDENCE/$3.json"
    fi ;;
  wire)
    echo wire >> "$GROOT_TEST_EVIDENCE/calls"
    mkdir -p .groot
    echo '{"version":1,"operations":[],"sectionHashes":{"operations":"37517e5f3dc66819f61f5a7bb8ace1921282415f10551d2defa5c3eb0985b570"},"generatedFiles":{}}' > .groot/state.json ;;
  check-wire) echo check-wire >> "$GROOT_TEST_EVIDENCE/calls" ;;
  *) exit 99 ;;
esac
`,
		"npm": `#!/bin/sh
set -eu
if [ "$1 $2" = "run build" ]; then
  echo build >> "$GROOT_TEST_EVIDENCE/calls"
  [ "$GROOT_TEST_EVIDENCE_BUILD_WRITE" = contract ]
  echo '{}' > api/openapi.json
  exit 0
fi
[ "$1 $2 $3" = "run --silent typecheck" ]
echo typecheck >> "$GROOT_TEST_EVIDENCE/calls"
case "$GROOT_TEST_EVIDENCE_TYPECHECK_WRITE" in
  1) echo 'version: 1' > src/modules/shop/groot.model.yaml ;;
  contract) echo '{}' > api/openapi.json ;;
  addition) echo 'export {}' > src/added.ts ;;
  output) mkdir -p dist; echo 'export {}' > dist/index.js; echo state > tsconfig.tsbuildinfo ;;
esac
if [ "$GROOT_TEST_EVIDENCE_TYPECHECK_FAIL" = 1 ]; then
  echo 'src/index.ts(1,2): error TS2322: failure'
  exit 1
fi
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(data), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(project)
	fixture.response(t, "config", "[]")
	fixture.response(t, "check", "[]")
	return fixture
}

func (fixture typeScriptEvidenceFixture) response(t *testing.T, name, payload string) {
	t.Helper()
	operation := strings.TrimSuffix(name, "-wired")
	data, err := json.Marshal(map[string]any{"protocolVersion": 1, "operation": operation, "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	writeDevFixture(t, fixture.dir, name+".json", string(data))
}

func (fixture typeScriptEvidenceFixture) expectCalls(t *testing.T, want ...string) {
	t.Helper()
	raw, err := os.ReadFile(fixture.trace)
	if err != nil {
		t.Fatal(err)
	}
	if calls := strings.Fields(string(raw)); !slices.Equal(calls, want) {
		t.Fatalf("native calls: got %v, want %v", calls, want)
	}
}

func (fixture typeScriptEvidenceFixture) resetCalls(t *testing.T) {
	t.Helper()
	if err := os.Remove(fixture.trace); err != nil {
		t.Fatal(err)
	}
}

func runEvidenceCommand(t *testing.T, args ...string) ([]byte, error) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	stdout := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = stdout }()
	commandErr := Run(args)
	output, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return output, commandErr
}
