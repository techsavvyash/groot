package fullmodel

import (
	"fmt"
	"maps"
	"slices"

	"github.com/techsavvyash/groot/runtimes/go/telemetry"
)

// Both standard instruments cover the registered operation boundary. The
// telemetry section remains incomplete for undiscovered custom instruments.
func registeredOperations(model row) []string {
	operations := map[string]bool{}
	for _, section := range []string{"routes", "tools"} {
		for _, entry := range rows(model, section) {
			if id := text(entry, "operationId"); id != "" {
				operations[id] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(operations))
}

func projectRuntimeTelemetry(model row) {
	instruments, ok := model["telemetry"].([]any)
	if !ok {
		return // The schema will report the malformed section.
	}
	operations := registeredOperations(model)
	if len(operations) == 0 {
		return
	}
	for _, instrument := range []struct{ id, name, kind, unit string }{
		{"telemetry:duration", telemetry.DurationMetric, "histogram", "s"},
		{"telemetry:operation-span", telemetry.OperationSpan, "span", ""},
	} {
		var existing row
		for _, entry := range rows(model, "telemetry") {
			if text(entry, "name") == instrument.name {
				existing = entry
				break
			}
		}
		if existing != nil {
			if _, present := existing["operationIds"]; !present {
				existing["operationIds"] = operations
			}
			continue
		}
		entry := row{
			"id": instrument.id, "name": instrument.name, "kind": instrument.kind, "operationIds": operations,
			"attributes": []string{"transport", "operation.id", "outcome", "error.code", "error.type"},
			"evidence":   "generated",
		}
		if instrument.unit != "" {
			entry["unit"] = instrument.unit
		}
		instruments = append(instruments, entry)
	}
	model["telemetry"] = instruments
}

func validateTelemetry(model row) error {
	seen := map[string]bool{}
	operations := registeredOperations(model)
	for _, entry := range rows(model, "telemetry") {
		name := text(entry, "name")
		if name != telemetry.DurationMetric && name != telemetry.OperationSpan {
			continue
		}
		if seen[name] {
			return fmt.Errorf("duplicate %s instrument", name)
		}
		seen[name] = true
		if _, supplied := entry["operationIds"]; supplied {
			declared := stringsField(entry, "operationIds")
			slices.Sort(declared)
			if !slices.Equal(declared, operations) {
				return fmt.Errorf("%s must cover registered HTTP and MCP operations", name)
			}
		}
	}
	return nil
}
