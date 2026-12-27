package groot

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strconv"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/internal/jsonnumber"
)

// Validate exact integers at structurally declared input positions. The schema
// validator receives float64 values, which can round a fraction to an integer.
func (v *toolInputValidator) invalidExactToolIntegers(value json.RawMessage) (bool, []string) {
	// Avoid a second decode for plain integer tokens. A digit followed by
	// a decimal point or exponent inside a string is harmless here.
	if !hasScaledNumber(value) {
		return false, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var input any
	if err := decoder.Decode(&input); err != nil {
		return true, nil
	}
	var paths []string
	invalid := v.invalidNumbers(v.root.Schema(), input, "", true, 0, &paths)
	return invalid, paths
}

// Follow only known schema names when building a public path. Still reject a
// fractional value under an additionalProperties rule without echoing its key.
func (v *toolInputValidator) invalidNumbers(schema *jsonschema.Schema, input any, path string, named bool, depth int, paths *[]string) bool {
	if schema == nil || depth > 64 {
		return false
	}
	if schema.Ref != "" {
		return v.invalidNumbers(v.definition(schema.Ref), input, path, named, depth+1, paths)
	}
	invalid := false
	for _, branch := range schema.AllOf {
		if v.invalidNumbers(branch, input, path, named, depth+1, paths) {
			invalid = true
		}
	}
	switch value := input.(type) {
	case json.Number:
		_, overflow := value.Float64()
		integer := schema.Type == "integer" || slices.Contains(schema.Types, "integer") && !slices.Contains(schema.Types, "number")
		if overflow != nil || integer && fractional(value) {
			addFieldPath(paths, path)
			return true
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(value)) {
			property, present := schema.Properties[key]
			if !present && len(schema.PatternProperties) == 0 {
				property = schema.AdditionalProperties
			}
			field := path
			namedChild := present && named && fault.ValidFieldName(key)
			if namedChild {
				field = joinProperty(path, key)
			}
			if v.invalidNumbers(property, value[key], field, namedChild, depth+1, paths) {
				invalid = true
				if len(*paths) >= 32 {
					return true
				}
			}
		}
	case []any:
		for index, child := range value {
			field := path
			if named {
				field = path + "[" + strconv.Itoa(index) + "]"
			}
			if v.invalidNumbers(toolItemSchema(schema, index), child, field, named, depth+1, paths) {
				invalid = true
				if len(*paths) >= 32 {
					return true
				}
			}
		}
	}
	return invalid
}

func fractional(value json.Number) bool {
	_, err := jsonnumber.Int64(value.String())
	return err == jsonnumber.ErrFraction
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
