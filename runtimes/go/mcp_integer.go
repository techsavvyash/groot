package groot

import (
	"bytes"
	"encoding/json"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/techsavvyash/groot/runtimes/go/internal/jsonnumber"
)

// Validate exact integers at structurally declared input positions. The schema
// validator receives float64 values, which can round a fraction to an integer.
func invalidExactToolIntegers(schema *jsonschema.Schema, value json.RawMessage) bool {
	// Avoid a second decode for plain integer tokens. A digit followed by
	// a decimal point or exponent inside a string is harmless here.
	if !hasScaledNumber(value) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var input any
	if err := decoder.Decode(&input); err != nil {
		return true
	}
	return hasFractionalInteger(schema, input)
}

func hasFractionalInteger(schema *jsonschema.Schema, input any) bool {
	if schema == nil {
		return false
	}
	for _, branch := range schema.AllOf {
		if hasFractionalInteger(branch, input) {
			return true
		}
	}
	switch value := input.(type) {
	case json.Number:
		integer := schema.Type == "integer"
		for _, name := range schema.Types {
			if name == "number" {
				return false
			}
			integer = integer || name == "integer"
		}
		if integer {
			_, err := jsonnumber.Int64(value.String())
			return err == jsonnumber.ErrFraction
		}
	case map[string]any:
		for key, child := range value {
			property, present := schema.Properties[key]
			if !present && len(schema.PatternProperties) == 0 {
				property = schema.AdditionalProperties
			}
			if hasFractionalInteger(property, child) {
				return true
			}
		}
	case []any:
		for index, child := range value {
			item := schema.Items
			if index < len(schema.PrefixItems) {
				item = schema.PrefixItems[index]
			} else if schema.ItemsArray != nil {
				item = schema.AdditionalItems
				if index < len(schema.ItemsArray) {
					item = schema.ItemsArray[index]
				}
			}
			if hasFractionalInteger(item, child) {
				return true
			}
		}
	}
	return false
}

func hasScaledNumber(input []byte) bool {
	for i := 1; i < len(input); i++ {
		switch input[i] {
		case '.', 'e', 'E':
			if input[i-1] >= '0' && input[i-1] <= '9' {
				return true
			}
		}
	}
	return false
}
