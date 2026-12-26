package fullmodel

import (
	"fmt"
	"math/big"
	"slices"
)

func validateTypes(model row) error {
	for _, definition := range rows(model, "types") {
		if err := validateType(definition); err != nil {
			return fmt.Errorf("%s: %w", text(definition, "id"), err)
		}
	}
	return nil
}

func validateType(definition row) error {
	kind := text(definition, "kind")
	required := map[string][]string{
		"alias": {"baseTypeId"}, "reference": {"baseTypeId"},
		"list": {"elementTypeId"}, "set": {"elementTypeId"},
		"map":   {"keyTypeId", "elementTypeId"},
		"tuple": {"memberTypeIds"}, "union": {"memberTypeIds"},
		"enum": {"values"}, "generic": {"argumentTypeIds"},
		"intersection": {"memberTypeIds"}, "literal": {"values"},
		"discriminatedUnion": {"memberTypeIds", "discriminator"},
		"instance":           {"baseTypeId", "argumentTypeIds"}, "stream": {"elementTypeId"},
		"result": {"successTypeId", "errorTypeId"}, "unknown": {"reason"},
	}
	for _, key := range required[kind] {
		if definition[key] == nil {
			return fmt.Errorf("%s type requires %s", kind, key)
		}
	}
	allowed := map[string][]string{
		"baseTypeId":      {"alias", "reference", "generic", "parameter", "opaque", "enum", "instance"},
		"keyTypeId":       {"map"},
		"elementTypeId":   {"list", "set", "map", "stream"},
		"memberTypeIds":   {"tuple", "union", "intersection", "discriminatedUnion"},
		"argumentTypeIds": {"generic", "instance"},
		"fields":          {"record"},
		"values":          {"enum", "literal"},
	}
	allowed["successTypeId"] = []string{"result"}
	allowed["errorTypeId"] = []string{"result"}
	allowed["reason"] = []string{"unknown"}
	allowed["discriminator"] = []string{"discriminatedUnion"}
	if kind == "literal" {
		values, _ := definition["values"].([]any)
		if len(values) != 1 {
			return fmt.Errorf("literal type requires exactly one value")
		}
	}
	for _, key := range []string{"successTypeId", "errorTypeId", "discriminator", "reason", "baseTypeId", "keyTypeId", "elementTypeId", "memberTypeIds", "argumentTypeIds", "fields", "values"} {
		if definition[key] != nil && !slices.Contains(allowed[key], kind) {
			return fmt.Errorf("%s type cannot declare %s", kind, key)
		}
	}
	fields := map[string]bool{}
	for _, field := range rows(definition, "fields") {
		name := text(field, "name")
		if fields[name] {
			return fmt.Errorf("duplicate record field %s", name)
		}
		fields[name] = true
		if constraints, ok := field["constraints"].(row); ok {
			if err := validateTypeConstraints(constraints); err != nil {
				return fmt.Errorf("field %s: %w", name, err)
			}
		}
	}
	if constraints, ok := definition["constraints"].(row); ok {
		return validateTypeConstraints(constraints)
	}
	return nil
}

func validateTypeConstraints(constraints row) error {
	for _, pair := range [][2]string{{"min", "max"}, {"minimum", "maximum"}, {"minLength", "maxLength"}, {"precision", "scale"}} {
		lower, hasLower := number(constraints[pair[0]])
		upper, hasUpper := number(constraints[pair[1]])
		if pair[0] == "precision" {
			lower, upper = upper, lower
		}
		if hasLower && hasUpper && lower.Cmp(upper) > 0 {
			return fmt.Errorf("inconsistent %s and %s constraints", pair[0], pair[1])
		}
	}
	return nil
}

func number(value any) (*big.Rat, bool) {
	switch number := value.(type) {
	case int64:
		return new(big.Rat).SetInt64(number), true
	case int:
		return new(big.Rat).SetInt64(int64(number)), true
	case string:
		return new(big.Rat).SetString(number)
	case float64:
		rat := new(big.Rat).SetFloat64(number)
		return rat, rat != nil
	default:
		return nil, false
	}
}
