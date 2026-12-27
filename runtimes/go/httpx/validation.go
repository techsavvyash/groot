package httpx

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/validation"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/internal/jsonnumber"
)

var pathToken = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_-]*|\[[0-9]+\]`)

func validationFields(registry huma.Registry, op *huma.Operation, errors []*huma.ErrorDetail) []fault.FieldIssue {
	if op == nil {
		return nil
	}
	var paths []string
	for _, detail := range errors {
		if detail == nil || detail.Message == validation.MsgUnexpectedProperty || detail.Message == "unknown query parameter" {
			continue
		}
		prefix, path, _ := strings.Cut(detail.Location, ".")
		if strings.HasPrefix(prefix, "body[") {
			prefix, path = "body", strings.TrimPrefix(detail.Location, "body")
		}
		if prefix == "body" || prefix == "form" {
			if prefix == "body" && path == "" && detail.Message == errJSONInteger.Error() {
				if raw, ok := detail.Value.(string); ok {
					paths = append(paths, exactIntegerFields(registry, op.RequestBody, raw)...)
				}
			} else {
				paths = append(paths, bodyFields(registry, op.RequestBody, path, detail.Message)...)
			}
			continue
		}
		if fault.ValidFieldPath(path) {
			for _, param := range op.Parameters {
				if param == nil || param.In != prefix {
					continue
				}
				tokens := pathToken.FindAllString(path, -1)
				if tokens[0] == param.Name && (len(tokens) == 1 || len(schemasAt(registry, param.Schema, tokens[1:], 0)) > 0) {
					paths = append(paths, path)
					break
				}
			}
		} else if path == "" && prefix != "" {
			// Huma's multipart file errors use the schema's property name
			// without the form prefix.
			paths = append(paths, bodyFields(registry, op.RequestBody, prefix, detail.Message)...)
		}
	}
	return fault.FieldIssues(paths)
}

func exactIntegerFields(registry huma.Registry, body *huma.RequestBody, raw string) []string {
	if body == nil {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil
	}
	var paths []string
	steps := 512
	for _, media := range body.Content {
		if media != nil {
			scanIntegers(registry, media.Schema, value, "", 0, &steps, &paths)
		}
	}
	return paths
}

func scanIntegers(registry huma.Registry, schema *huma.Schema, value any, path string, depth int, steps *int, paths *[]string) {
	if schema == nil || *steps == 0 || depth > 32 || len(*paths) >= 32 {
		return
	}
	*steps -= 1
	if schema.Ref != "" {
		scanIntegers(registry, registry.SchemaFromRef(schema.Ref), value, path, depth+1, steps, paths)
		return
	}
	switch value := value.(type) {
	case json.Number:
		if schema.Type == "integer" && fault.ValidFieldPath(path) {
			if _, err := jsonnumber.Int64(value.String()); err != nil {
				*paths = append(*paths, path)
			}
		}
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
			if child, ok := value[name]; ok && fault.ValidFieldName(name) {
				scanIntegers(registry, schema.Properties[name], child, childPath(path, name), depth+1, steps, paths)
			}
		}
	case []any:
		for index, child := range value {
			scanIntegers(registry, schema.Items, child, path+"["+strconv.Itoa(index)+"]", depth+1, steps, paths)
			if *steps == 0 || len(*paths) >= 32 {
				break
			}
		}
	}
}

func bodyFields(registry huma.Registry, body *huma.RequestBody, path, message string) []string {
	if body == nil || path != "" && !fault.ValidFieldPath(path) {
		return nil
	}
	tokens := pathToken.FindAllString(path, -1)
	var paths []string
	for _, media := range body.Content {
		if media == nil {
			continue
		}
		for _, schema := range schemasAt(registry, media.Schema, tokens, 0) {
			if missing := missingField(schema, path, message); missing != "" {
				paths = append(paths, missing)
			} else if path != "" {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

func schemasAt(registry huma.Registry, schema *huma.Schema, tokens []string, depth int) []*huma.Schema {
	if schema == nil || depth > 32 {
		return nil
	}
	if schema.Ref != "" {
		return schemasAt(registry, registry.SchemaFromRef(schema.Ref), tokens, depth+1)
	}
	var result []*huma.Schema
	if len(tokens) == 0 {
		result = append(result, schema)
	} else {
		child := schema.Properties[tokens[0]]
		if strings.HasPrefix(tokens[0], "[") {
			child = schema.Items
		}
		result = schemasAt(registry, child, tokens[1:], depth+1)
	}
	for _, branches := range [][]*huma.Schema{schema.AllOf, schema.AnyOf, schema.OneOf} {
		for _, branch := range branches {
			result = append(result, schemasAt(registry, branch, tokens, depth+1)...)
		}
	}
	return result
}

func missingField(schema *huma.Schema, path, message string) string {
	for _, name := range schema.Required {
		if fault.ValidFieldName(name) && message == huma.ErrorFormatter(validation.MsgExpectedRequiredProperty, name) {
			return childPath(path, name)
		}
	}
	for name, dependencies := range schema.DependentRequired {
		for _, dependent := range dependencies {
			if fault.ValidFieldName(dependent) && message == huma.ErrorFormatter(validation.MsgExpectedDependentRequiredProperty, dependent, name) {
				return childPath(path, dependent)
			}
		}
	}
	return ""
}

func childPath(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "." + name
}
