package fullmodel

import (
	"encoding/json"
	"errors"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	spec "github.com/techsavvyash/groot/spec/ir/v2"
)

// Diagnostic is the native subset required to report graph failures.
type Diagnostic struct {
	Rule        string   `json:"rule"`
	Severity    string   `json:"severity"`
	Message     string   `json:"message"`
	EntityID    string   `json:"entityId"`
	Remediation string   `json:"remediation"`
	Chain       []string `json:"chain"`
	Source      struct {
		File   string      `json:"file"`
		Line   json.Number `json:"line"`
		Column json.Number `json:"column"`
	} `json:"source"`
}

// Resolve the same section used for complete snapshots. Native checks
// can run before configuration and authored facts have been assembled.
var diagnosticSchema = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	var application jsonschema.Schema
	if err := json.Unmarshal(spec.ApplicationSchema, &application); err != nil {
		return nil, err
	}
	section := application.Properties["diagnostics"]
	if section == nil {
		return nil, errors.New("missing IR 2.0 diagnostics schema")
	}
	section.Defs = application.Defs
	return section.Resolve(nil)
})

// DecodeDiagnostics prevents malformed native data from hiding a graph error.
func DecodeDiagnostics(value any) ([]Diagnostic, error) {
	schema, err := diagnosticSchema()
	if err != nil {
		return nil, err
	}
	model, err := normalize(row{"diagnostics": value})
	if err != nil || schema.Validate(model["diagnostics"]) != nil {
		return nil, errors.New("invalid IR 2.0 diagnostics")
	}
	data, err := json.Marshal(model["diagnostics"])
	if err != nil {
		return nil, err
	}
	var result []Diagnostic
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, errors.New("invalid IR 2.0 diagnostic position")
	}
	return result, nil
}
