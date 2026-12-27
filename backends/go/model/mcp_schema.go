package model

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"math"
	"slices"

	"golang.org/x/tools/go/packages"
)

// mcpSchemaOverride reports whether the registration supplies a wire schema,
// including unsupported overrides that must not fall back to the Go DTO.
func (r *reader) mcpSchemaOverride(pkg *packages.Package, module string, entity row, metadata ast.Expr, direction, field string) bool {
	expression := r.field(pkg, metadata, field)
	if expression == nil {
		return false
	}
	if ident, ok := ast.Unparen(expression).(*ast.Ident); ok && pkg.TypesInfo.Uses[ident] == types.Universe.Lookup("nil") {
		return false
	}
	if id := r.mcpSchema(pkg, module, entity["id"].(string), direction, expression); id != "" {
		entity[direction+"TypeId"] = id
	}
	return true
}

// mcpSchema keeps each declared wire type distinct from its Go DTO and from
// overrides on other registrations.
func (r *reader) mcpSchema(pkg *packages.Package, module, entityID, direction string, expression ast.Expr) string {
	slug := entityID[len("tool:")+len(module)+1:]
	id := "type:" + module + "/wire/mcp/" + slug + "/" + direction
	projection := mcpSchemaProjection{reader: r, pkg: pkg, module: module, types: make(map[string]row), remaining: 256}
	root, ok := projection.read(expression, id, direction, 0)
	if !ok || root["kind"] != "record" || root["nullable"] == true {
		r.incomplete["types"] = true
		r.diagnostic("GRT401", "warning", "cannot project explicit MCP "+direction+" schema as an inline closed object with supported JSON Schema fields", entityID, r.source(pkg, expression.Pos()))
		return ""
	}
	maps.Copy(r.types, projection.types)
	return id
}

type mcpSchemaProjection struct {
	reader    *reader
	pkg       *packages.Package
	module    string
	types     map[string]row
	remaining int
}

func (p *mcpSchemaProjection) read(expr ast.Expr, id, name string, depth int) (row, bool) {
	if depth > 12 || p.remaining == 0 {
		return nil, false
	}
	p.remaining--
	schema, ok := mcpSchemaObject(p.pkg, expr)
	if !ok {
		return nil, false
	}
	kind, nullable, ok := mcpSchemaKind(p.pkg, schema["type"])
	if !ok {
		return nil, false
	}
	entity := row{"id": id, "moduleId": "module:" + p.module, "space": "wire", "kind": "scalar", "name": name, "evidence": "declared"}
	setSource(entity, p.reader.source(p.pkg, expr.Pos()))
	if nullable {
		entity["nullable"] = true
	}
	allowed := []string{"type", "title", "description"}
	switch kind {
	case "object":
		allowed = append(allowed, "properties", "required", "additionalProperties")
		fields, ok := p.readFields(schema, id, depth)
		if !ok {
			return nil, false
		}
		entity["kind"], entity["fields"] = "record", fields
	case "array":
		allowed = append(allowed, "items", "minItems", "maxItems", "uniqueItems")
		itemID := id + "/item"
		if _, ok := p.read(schema["items"], itemID, "item", depth+1); !ok {
			return nil, false
		}
		entity["kind"], entity["elementTypeId"] = "list", itemID
	case "integer", "number":
		allowed = append(allowed, "minimum", "maximum")
		entity["representation"] = kind
	case "boolean":
		entity["representation"] = kind
	case "string":
		allowed = append(allowed, "minLength", "maxLength")
		entity["representation"] = kind
	default:
		return nil, false
	}
	for key := range schema {
		if !slices.Contains(allowed, key) {
			return nil, false
		}
	}
	if constraints, ok := p.constraints(schema); !ok {
		return nil, false
	} else if len(constraints) > 0 {
		entity["constraints"] = constraints
	}
	p.types[id] = entity
	return entity, true
}

func (p *mcpSchemaProjection) readFields(schema map[string]ast.Expr, id string, depth int) ([]row, bool) {
	closed := mcpSchemaConstant(p.pkg, schema["additionalProperties"])
	if closed == nil || closed.Kind() != constant.Bool || constant.BoolVal(closed) {
		return nil, false
	}
	var properties map[string]ast.Expr
	if expression := schema["properties"]; expression != nil {
		var ok bool
		properties, ok = mcpSchemaObject(p.pkg, expression)
		if !ok || len(properties) > p.remaining {
			return nil, false
		}
	}
	required := make(map[string]bool)
	if schema["required"] != nil {
		names, ok := mcpSchemaStrings(p.pkg, schema["required"])
		if !ok {
			return nil, false
		}
		for _, name := range names {
			if required[name] || properties[name] == nil {
				return nil, false
			}
			required[name] = true
		}
	}
	fields := make([]row, 0, len(properties))
	for _, key := range slices.Sorted(maps.Keys(properties)) {
		hash := sha256.Sum256([]byte(key))
		child := id + fmt.Sprintf("/field-%x", hash[:8])
		fieldType, ok := p.read(properties[key], child, key, depth+1)
		if !ok {
			return nil, false
		}
		field := row{"name": key, "typeId": child, "optional": !required[key], "nullable": fieldType["nullable"] == true}
		setSource(field, p.reader.source(p.pkg, properties[key].Pos()))
		fields = append(fields, field)
	}
	return fields, true
}

func (p *mcpSchemaProjection) constraints(schema map[string]ast.Expr) (row, bool) {
	result := row{}
	for key, target := range map[string]string{"minItems": "minLength", "maxItems": "maxLength", "minLength": "minLength", "maxLength": "maxLength"} {
		if expr := schema[key]; expr != nil {
			value := mcpSchemaConstant(p.pkg, expr)
			if value == nil || value.Kind() != constant.Int {
				return nil, false
			}
			length, exact := constant.Int64Val(value)
			if !exact || length < 0 {
				return nil, false
			}
			result[target] = length
		}
	}
	if min, ok := result["minLength"].(int64); ok {
		if max, ok := result["maxLength"].(int64); ok && min > max {
			return nil, false
		}
	}
	for key, target := range map[string]string{"minimum": "min", "maximum": "max"} {
		if expr := schema[key]; expr != nil {
			value := mcpSchemaConstant(p.pkg, expr)
			if value == nil || value.Kind() != constant.Int && value.Kind() != constant.Float {
				return nil, false
			}
			if value.Kind() == constant.Int {
				number, exact := constant.Int64Val(value)
				if !exact {
					return nil, false
				}
				result[target] = number
			} else {
				number, _ := constant.Float64Val(value)
				if math.IsInf(number, 0) || math.IsNaN(number) {
					return nil, false
				}
				result[target] = number
			}
		}
	}
	if min, max := mcpSchemaConstant(p.pkg, schema["minimum"]), mcpSchemaConstant(p.pkg, schema["maximum"]); min != nil && max != nil && constant.Compare(min, token.GTR, max) {
		return nil, false
	}
	if expr := schema["uniqueItems"]; expr != nil {
		value := mcpSchemaConstant(p.pkg, expr)
		if value == nil || value.Kind() != constant.Bool {
			return nil, false
		}
		result["unique"] = constant.BoolVal(value)
	}
	return result, true
}

func mcpSchemaObject(pkg *packages.Package, expr ast.Expr) (map[string]ast.Expr, bool) {
	source, ok := ast.Unparen(expr).(*ast.CompositeLit)
	if !ok || len(source.Elts) > 256 {
		return nil, false
	}
	typ := pkg.TypesInfo.TypeOf(source)
	if typ == nil {
		return nil, false
	}
	object, ok := types.Unalias(typ).(*types.Map)
	if !ok || !types.Identical(object.Key(), types.Typ[types.String]) {
		return nil, false
	}
	fields := make(map[string]ast.Expr, len(source.Elts))
	for _, element := range source.Elts {
		pair, ok := element.(*ast.KeyValueExpr)
		if !ok {
			return nil, false
		}
		key := mcpSchemaString(pkg, pair.Key)
		if key == "" || len(key) > 128 || fields[key] != nil {
			return nil, false
		}
		fields[key] = pair.Value
	}
	return fields, true
}

func mcpSchemaStrings(pkg *packages.Package, expr ast.Expr) ([]string, bool) {
	values, ok := ast.Unparen(expr).(*ast.CompositeLit)
	if !ok || len(values.Elts) > 256 {
		return nil, false
	}
	typ := pkg.TypesInfo.TypeOf(values)
	if typ == nil {
		return nil, false
	}
	switch actual := types.Unalias(typ).(type) {
	case *types.Slice:
	case *types.Array:
		if actual.Len() != int64(len(values.Elts)) {
			return nil, false
		}
	default:
		return nil, false
	}
	result := make([]string, 0, len(values.Elts))
	for _, element := range values.Elts {
		value := mcpSchemaString(pkg, element)
		if value == "" {
			return nil, false
		}
		result = append(result, value)
	}
	return result, true
}

func mcpSchemaKind(pkg *packages.Package, expr ast.Expr) (string, bool, bool) {
	if kind := mcpSchemaString(pkg, expr); kind != "" {
		return kind, false, true
	}
	types, ok := mcpSchemaStrings(pkg, expr)
	if !ok || len(types) != 2 {
		return "", false, false
	}
	if types[0] == "null" {
		return types[1], true, true
	}
	return types[0], true, types[1] == "null"
}

func mcpSchemaString(pkg *packages.Package, expr ast.Expr) string {
	if value := mcpSchemaConstant(pkg, expr); value != nil && value.Kind() == constant.String {
		return constant.StringVal(value)
	}
	return ""
}

func mcpSchemaConstant(pkg *packages.Package, expr ast.Expr) constant.Value {
	value := pkg.TypesInfo.Types[expr]
	if value.Type != nil {
		// A named type could provide custom JSON marshaling.
		if _, ok := types.Unalias(value.Type).(*types.Basic); ok {
			return value.Value
		}
	}
	return nil
}
