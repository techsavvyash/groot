package fullmodel

import (
	"errors"
	"maps"
	"slices"

	"github.com/techsavvyash/groot/runtimes/go/telemetry"
)

// Duration is a property of the common operation boundary. Keep the telemetry
// section incomplete for custom instruments that a backend cannot discover.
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
	for _, entry := range rows(model, "telemetry") {
		if text(entry, "name") == telemetry.DurationMetric {
			if _, present := entry["operationIds"]; !present {
				entry["operationIds"] = operations
			}
			return
		}
	}
	model["telemetry"] = append(instruments, row{
		"id": "telemetry:duration", "name": telemetry.DurationMetric,
		"kind": "histogram", "unit": "s", "operationIds": operations,
		"attributes": []string{"transport", "operation.id", "outcome", "error.code", "error.type"},
		"evidence":   "generated",
	})
}

func validateTelemetry(model row) error {
	found := false
	for _, entry := range rows(model, "telemetry") {
		if text(entry, "name") != telemetry.DurationMetric {
			continue
		}
		if found {
			return errors.New("duplicate groot.operation.duration instrument")
		}
		found = true
		if _, supplied := entry["operationIds"]; supplied {
			declared := stringsField(entry, "operationIds")
			slices.Sort(declared)
			if !slices.Equal(declared, registeredOperations(model)) {
				return errors.New("groot.operation.duration must cover registered HTTP and MCP operations")
			}
		}
	}
	return nil
}
