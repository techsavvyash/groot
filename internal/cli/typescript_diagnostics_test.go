package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestTypeScriptGraphDiagnostics(t *testing.T) {
	model := map[string]any{"diagnostics": []any{
		map[string]any{
			"rule": "groot.graph.cycle", "severity": "error", "message": "Provider cycle",
			"chain":  []string{"provider:shop/A", "provider:shop/B"},
			"source": map[string]any{"file": "src/modules/shop/module.ts", "line": 14, "column": 7},
		},
		map[string]any{"rule": "groot.binding.ambiguous", "severity": "error", "message": "Multiple bindings", "entityId": "port:shop/outbound/Store"},
		map[string]any{"rule": "GRT999", "severity": "warning", "message": "Unused declaration"},
	}}
	got := typeScriptGraphDiagnostics(model)
	if len(got) != 2 || got[0].Rule != "GRT203" || got[1].Rule != "GRT204" || got[1].File != "src/modules/shop/module.ts" ||
		got[1].Line != 14 || got[1].Column != 7 || got[1].Remediation == "" ||
		!slices.Equal(got[1].Chain, []string{"provider:shop/A", "provider:shop/B", "provider:shop/A"}) {
		t.Fatalf("invalid graph diagnostics: %+v", got)
	}
}

func TestTypeScriptGraphDiagnosticsRetainRuleForOversizePosition(t *testing.T) {
	model := map[string]any{"diagnostics": []any{map[string]any{
		"rule": "groot.graph.cycle", "severity": "error", "message": "Provider cycle",
		"source": map[string]any{"file": "src/app.ts", "line": 1e22, "column": 3},
	}}}
	got := typeScriptGraphDiagnostics(model)
	if len(got) != 1 || got[0].Rule != "GRT204" || got[0].File != "src/app.ts" || got[0].Line != 0 || got[0].Column != 0 {
		t.Fatalf("out-of-range position hid graph diagnostic: %+v", got)
	}
}

func TestNativeTypeScriptDiagnosticsOmitCompilerContents(t *testing.T) {
	rows := nativeTypeScriptDiagnostics("src/main.ts(3,8): error TS2322: Type 'private-value' is not assignable.\n  private-value\n")
	if len(rows) != 1 || rows[0].Line != 3 || rows[0].Column != 8 || rows[0].Message != "TS2322" ||
		strings.Contains(rows[0].Remediation, "private-value") {
		t.Fatalf("invalid typecheck diagnostics: %+v", rows)
	}
}
