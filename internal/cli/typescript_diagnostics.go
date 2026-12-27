package cli

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/internal/fullmodel"
)

func typeScriptGraphDiagnostics(model map[string]any) []typeScriptDiagnostic {
	rows, err := fullmodel.DecodeDiagnostics(model["diagnostics"])
	if err != nil {
		return []typeScriptDiagnostic{{Rule: "GRT100", Message: "Invalid IR 2.0 diagnostics", Remediation: "Update the TypeScript backend and recheck the source."}}
	}
	var result []typeScriptDiagnostic
	for _, row := range rows {
		if row.Severity != "error" {
			continue
		}
		rule := map[string]string{
			"groot.requirement.unresolved": "GRT202",
			"groot.requirement.visibility": "GRT102",
			"groot.binding.unresolved":     "GRT202",
			"groot.binding.ambiguous":      "GRT203",
			"groot.graph.cycle":            "GRT204",
			"groot.module.unresolved":      "GRT102",
			"groot.module.cycle":           "GRT104",
			"groot.family.unsupported":     "GRT203",
		}[row.Rule]
		if rule == "" {
			rule = "GRT100"
		}
		chain := row.Chain
		if len(chain) == 0 && row.EntityID != "" {
			chain = []string{row.EntityID}
		}
		if (rule == "GRT204" || rule == "GRT104") && len(chain) > 0 && (len(chain) == 1 || chain[0] != chain[len(chain)-1]) {
			chain = append(chain, chain[0])
		}
		remediation := row.Remediation
		if remediation == "" {
			remediation = ruleGuidance[rule][1]
		}
		d := typeScriptDiagnostic{Rule: rule, Chain: chain, Message: row.Message, Remediation: remediation}
		if filepath.IsLocal(row.Source.File) {
			d.File = filepath.ToSlash(row.Source.File)
			// A schema-valid position can exceed a machine int. Keep the
			// diagnostic and omit coordinates the CLI cannot display.
			if line, err := strconv.Atoi(row.Source.Line.String()); err == nil {
				d.Line = line
				if column, err := strconv.Atoi(row.Source.Column.String()); err == nil {
					d.Column = column
				}
			}
		}
		result = append(result, d)
	}
	sortTypeScriptDiagnostics(result)
	return result
}

var typeScriptCompilerPosition = regexp.MustCompile(`^([^()]+\.[cm]?tsx?)\(([0-9]+),([0-9]+)\): error (TS[0-9]+):`)

func nativeTypeScriptDiagnostics(output string) []typeScriptDiagnostic {
	const remediation = "Run npm run typecheck locally and fix the reported TypeScript error."
	var result []typeScriptDiagnostic
	for _, line := range strings.Split(output, "\n") {
		match := typeScriptCompilerPosition.FindStringSubmatch(line)
		if match == nil || !filepath.IsLocal(match[1]) {
			continue
		}
		lineNumber, _ := strconv.Atoi(match[2])
		column, _ := strconv.Atoi(match[3])
		result = append(result, typeScriptDiagnostic{Rule: "GRT100", File: filepath.ToSlash(match[1]), Line: lineNumber, Column: column, Message: match[4], Remediation: remediation})
	}
	if len(result) == 0 {
		result = append(result, typeScriptDiagnostic{Rule: "GRT100", Message: "TypeScript source failed native typechecking", Remediation: remediation})
	}
	sortTypeScriptDiagnostics(result)
	return result
}

func sortTypeScriptDiagnostics(rows []typeScriptDiagnostic) {
	slices.SortStableFunc(rows, func(a, b typeScriptDiagnostic) int {
		if order := strings.Compare(a.File, b.File); order != 0 {
			return order
		}
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		if a.Column != b.Column {
			return a.Column - b.Column
		}
		if order := strings.Compare(a.Rule, b.Rule); order != 0 {
			return order
		}
		if order := slices.Compare(a.Chain, b.Chain); order != 0 {
			return order
		}
		return strings.Compare(a.Message, b.Message)
	})
}

var typeScriptContractPosition = regexp.MustCompile(`^(GRT50[1-4]) ([^:\n]+):([0-9]+):([0-9]+): ([^\n]+)$`)

func typeScriptContractDiagnostic(err error) typeScriptDiagnostic {
	match := typeScriptContractPosition.FindStringSubmatch(err.Error())
	if match == nil || !filepath.IsLocal(match[2]) {
		return typeScriptDiagnostic{Rule: "GRT401", Message: "Native transport schema cannot be projected", Remediation: err.Error()}
	}
	line, _ := strconv.Atoi(match[3])
	column, _ := strconv.Atoi(match[4])
	return typeScriptDiagnostic{Rule: match[1], File: filepath.ToSlash(match[2]), Line: line, Column: column, Message: match[5], Remediation: ruleGuidance[match[1]][1]}
}
