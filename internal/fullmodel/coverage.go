package fullmodel

import (
	"fmt"
	"maps"
	"slices"
)

var coverageSections = []string{"events", "links", "storage", "telemetry", "workflows"}

// A coverage claim is owned by a native module. It is source input only and
// never copied into the portable snapshot.
type coverageClaims map[string]map[string]bool

func (claims coverageClaims) record(model, authored row, owner string, raw any) error {
	values, ok := raw.([]any)
	if !ok || len(values) == 0 {
		return fmt.Errorf("covers must be a nonempty list")
	}
	moduleID := "module:" + owner
	for _, module := range rows(model, "modules") {
		if text(module, "id") == moduleID && hasInventoryEvidence(module) {
			seen := map[string]bool{}
			for _, value := range values {
				section, ok := value.(string)
				if !ok || !slices.Contains(coverageSections, section) {
					return fmt.Errorf("covers accepts only events, links, storage, telemetry and workflows")
				}
				if seen[section] {
					return fmt.Errorf("duplicate covers section %s", section)
				}
				seen[section] = true
				if _, ok := authored[section].([]any); !ok {
					return fmt.Errorf("covers requires an explicit %s list", section)
				}
				if claims[section] == nil {
					claims[section] = map[string]bool{}
				}
				claims[section][moduleID] = true
			}
			return nil
		}
	}
	return fmt.Errorf("covers requires a native declaration for %s", moduleID)
}

func hasInventoryEvidence(fields row) bool {
	evidence := text(fields, "evidence")
	return evidence == "native" || evidence == "declared"
}

// Only fill a native omission. Coverage cannot override native incompleteness,
// and a module inventory with warnings about missing modules cannot prove that
// every module has made a claim.
func (claims coverageClaims) resolve(model row, missing, incomplete map[string]bool, workflowInventoryComplete bool) {
	modules := rows(model, "modules")
	if len(claims) == 0 || len(modules) == 0 || missing["modules"] || incomplete["modules"] {
		return
	}
	for _, module := range modules {
		if !hasInventoryEvidence(module) {
			return
		}
	}
	for _, diagnostic := range rows(model, "diagnostics") {
		if text(diagnostic, "severity") == "error" {
			return
		}
	}
	for section, owners := range claims {
		if !missing[section] || incomplete[section] || slices.ContainsFunc(modules, func(module row) bool {
			return !owners[text(module, "id")]
		}) {
			continue
		}
		switch section {
		case "workflows":
			if !workflowInventoryComplete || !workflowCoverage(model) {
				continue
			}
		case "storage":
			if !storageCoverage(model) {
				continue
			}
		}
		delete(missing, section)
	}
}

func workflowCoverage(model row) bool {
	for _, transport := range []struct{ section, address string }{{"routes", "path"}, {"tools", "name"}} {
		for _, registration := range rows(model, transport.section) {
			expression, _ := registration[transport.address].(row)
			if !resolvedCoverageAddress(expression) {
				return false
			}
		}
	}
	operations := map[string]string{}
	for _, operation := range rows(model, "operations") {
		operations[text(operation, "id")] = text(operation, "moduleId")
	}
	for _, workflow := range rows(model, "workflows") {
		operation := text(workflow, "operationId")
		owner := operations[operation]
		if owner == "" || owner != text(workflow, "moduleId") || workflow["complete"] != true || !hasInventoryEvidence(workflow) {
			return false
		}
		delete(operations, operation)
	}
	return len(operations) == 0
}

func resolvedCoverageAddress(expression row) bool {
	switch text(expression, "kind") {
	case "literal", "config":
		return true
	case "concat":
		parts := rows(expression, "parts")
		return len(parts) != 0 && !slices.ContainsFunc(parts, func(part row) bool {
			return !resolvedCoverageAddress(part)
		})
	default:
		return false
	}
}

func storageCoverage(model row) bool {
	ports, providers := indexCoverageRows(model, "ports"), indexCoverageRows(model, "providers")
	families, requirements := indexCoverageRows(model, "families"), indexCoverageRows(model, "requirements")
	bindings := map[string]row{}
	for _, binding := range rows(model, "bindings") {
		bindings[text(binding, "requirementId")] = binding
	}
	for _, storage := range rows(model, "storage") {
		portID := text(storage, "portId")
		port := ports[portID]
		owner := text(storage, "moduleId")
		if !hasInventoryEvidence(storage) || !hasInventoryEvidence(port) || text(port, "direction") != "outbound" || text(port, "moduleId") != owner {
			return false
		}
		expected := map[string]bool{}
		var targets []string
		for id, provider := range providers {
			if text(provider, "kind") != "candidate" && slices.Contains(stringsField(provider, "portIds"), portID) {
				targets = append(targets, id)
				expected[id] = true
			}
		}
		for id, family := range families {
			if !slices.Contains(stringsField(family, "portIds"), portID) {
				continue
			}
			if !hasInventoryEvidence(family) || text(family, "moduleId") != owner {
				return false
			}
			targets = append(targets, id)
			for _, candidate := range rows(family, "candidates") {
				expected[text(candidate, "providerId")] = true
			}
		}
		if len(targets) != 1 || len(expected) == 0 {
			return false
		}
		for id, requirement := range requirements {
			if text(requirement, "portId") == portID && text(bindings[id], "targetId") != targets[0] {
				return false
			}
		}
		actual := map[string]bool{}
		for _, implementation := range rows(storage, "implementations") {
			id := text(implementation, "providerId")
			provider := providers[id]
			if actual[id] || !hasInventoryEvidence(provider) || text(provider, "moduleId") != owner ||
				!slices.Contains(stringsField(provider, "portIds"), portID) {
				return false
			}
			actual[id] = true
		}
		if !maps.Equal(expected, actual) {
			return false
		}
	}
	return true
}

func indexCoverageRows(model row, section string) map[string]row {
	out := map[string]row{}
	for _, item := range rows(model, section) {
		out[text(item, "id")] = item
	}
	return out
}
