package modelquery

import (
	"fmt"
	"slices"
)

// A newly incomplete inventory can hide a regression. Treat lost evidence
// conservatively at the release gate, separate from actual wire changes.
// An unchanged partial document still has an empty self-diff.
func compareAnalysis(add architectureReporter, base, current Record) {
	before, after := stringList(base, "incomplete"), stringList(current, "incomplete")
	for _, section := range after {
		if !slices.Contains(before, section) {
			add("analysis", section, "section became incomplete", true)
		}
	}
	for _, section := range before {
		if !slices.Contains(after, section) {
			add("analysis", section, "section is now complete", false)
		}
	}

	// Group by stable identity. Never copy messages, locations, arbitrary
	// source text or deployment values into a machine-readable diff.
	type diagnostic struct{ rule, severity, entity string }
	counts := map[diagnostic]int{}
	count := func(model Record, sign int) {
		for _, row := range Rows(model, "diagnostics") {
			id := diagnostic{Text(row, "rule"), Text(row, "severity"), Text(row, "entityId")}
			counts[id] += sign
		}
	}
	count(base, -1)
	count(current, 1)
	for id, delta := range counts {
		if delta == 0 {
			continue
		}
		key := id.rule
		if id.entity != "" {
			key += "/" + id.entity
		}
		add("analysis", key, fmt.Sprintf("%s diagnostic count changed by %+d", id.severity, delta), delta > 0 && id.severity == "error")
	}
}
