package model

import (
	"crypto/sha256"
	"fmt"
	"go/types"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/internal/irjson"
)

var unsafeID = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func safeID(text string) string {
	text = strings.Trim(unsafeID.ReplaceAllString(text, "-"), "-.")
	if text == "" {
		return "anonymous"
	}
	return text
}

func typeSuffix(t types.Type) string {
	display := types.TypeString(t, func(pkg *types.Package) string { return pkg.Path() })
	switch actual := t.(type) {
	case *types.Basic:
		return safeID(actual.Name())
	case *types.Named:
		if actual.Obj().Pkg() == nil {
			return safeID(actual.Obj().Name())
		}
	}
	hash := sha256.Sum256([]byte(display))
	name := types.TypeString(t, func(pkg *types.Package) string { return pkg.Name() })
	if len(name) > 32 {
		name = name[:32]
	}
	return fmt.Sprintf("%s-%x", safeID(name), hash[:5])
}

func (r *reader) describeType(module, space string, t types.Type) string {
	if space == "domain" {
		if named, ok := types.Unalias(t).(*types.Named); ok && named.Obj().Pkg() != nil {
			if owner, _ := featureOf(named.Obj().Pkg().Path()); r.modules["module:"+owner] != nil {
				module = owner
			}
		}
	}
	id := "type:" + module + "/" + space + "/" + typeSuffix(t)
	publicSpace := space
	if space == "huma" {
		publicSpace = "wire"
		id = "type:" + module + "/wire/http/" + typeSuffix(t)
	}
	if r.types[id] != nil {
		return id
	}
	entity := row{
		"id": id, "moduleId": "module:" + module, "space": publicSpace, "kind": "opaque",
		"name": types.TypeString(t, func(pkg *types.Package) string { return pkg.Name() }), "evidence": "native",
	}
	r.types[id] = entity
	if name, ok := t.(*types.Alias); ok {
		entity["kind"] = "alias"
		entity["baseTypeId"] = r.describeType(module, space, name.Rhs())
		return id
	}
	if named, ok := t.(*types.Named); ok {
		if pkg := named.Obj().Pkg(); pkg != nil {
			setSource(entity, r.source(r.packages[pkg.Path()], named.Obj().Pos()))
		}
		// Wire payloads need the instantiated shape, with concrete type
		// arguments already substituted by go/types.
		if named.TypeArgs().Len() > 0 && space == "domain" {
			var arguments []string
			for index := 0; index < named.TypeArgs().Len(); index++ {
				arguments = append(arguments, r.describeType(module, space, named.TypeArgs().At(index)))
			}
			entity["kind"] = "generic"
			entity["argumentTypeIds"] = arguments
			return id
		}
		t = named.Underlying()
	}
	switch actual := t.(type) {
	case *types.Basic:
		entity["kind"] = "scalar"
		entity["representation"] = actual.Name()
	case *types.Pointer:
		entity["kind"] = "reference"
		entity["baseTypeId"] = r.describeType(module, space, actual.Elem())
		entity["nullable"] = true
	case *types.Array:
		entity["kind"] = "list"
		entity["elementTypeId"] = r.describeType(module, space, actual.Elem())
		entity["constraints"] = row{"minLength": actual.Len(), "maxLength": actual.Len()}
	case *types.Slice:
		entity["kind"] = "list"
		entity["elementTypeId"] = r.describeType(module, space, actual.Elem())
		entity["nullable"] = true
	case *types.Map:
		entity["kind"] = "map"
		entity["keyTypeId"] = r.describeType(module, space, actual.Key())
		entity["elementTypeId"] = r.describeType(module, space, actual.Elem())
		entity["nullable"] = true
	case *types.Struct:
		entity["kind"] = "record"
		entity["fields"] = r.fields(module, space, actual)
	case *types.TypeParam:
		entity["kind"] = "parameter"
	default:
		r.incomplete["types"] = true
	}
	return id
}

func (r *reader) fields(module, space string, record *types.Struct) []row {
	fields := make([]row, 0, record.NumFields())
	for index := 0; index < record.NumFields(); index++ {
		field := record.Field(index)
		if !field.Exported() {
			continue
		}
		tag := reflect.StructTag(record.Tag(index))
		name := field.Name()
		optional := false
		if space == "wire" || space == "huma" || space == "parameters" {
			jsonName, spec, _ := strings.Cut(tag.Get("json"), ",")
			if jsonName == "-" {
				continue
			}
			if jsonName != "" {
				name = jsonName
			}
			for _, option := range strings.Split(spec, ",") {
				optional = optional || option == "omitempty" || option == "omitzero"
			}
			switch tag.Get("required") {
			case "true":
				optional = false
			case "false":
				optional = true
			}
		}
		if space == "parameters" {
			var location string
			name, location = humaParameter(tag)
			if location == "" {
				continue
			}
			optional = location != "path" && tag.Get("required") != "true"
		}
		nullable := false
		switch field.Type().Underlying().(type) {
		case *types.Pointer, *types.Slice, *types.Map, *types.Interface:
			nullable = true
		}
		fieldSpace := space
		if space == "parameters" {
			fieldSpace = "huma"
		}
		fieldType := field.Type()
		if space == "huma" || space == "parameters" {
			switch tag.Get("nullable") {
			case "true":
				nullable = true
			case "false":
				nullable = false
			default:
				if _, ptr := field.Type().Underlying().(*types.Pointer); ptr && optional && strings.Contains(tag.Get("json"), ",omitempty") {
					nullable = false
				}
			}
			if pointer, ok := fieldType.Underlying().(*types.Pointer); ok && !nullable {
				fieldType = pointer.Elem()
			}
		}
		typeID := r.describeType(module, fieldSpace, fieldType)
		if space == "huma" || space == "parameters" {
			if enum := tag.Get("enum"); enum != "" {
				if values, ok := humaEnum(field.Type(), enum); ok {
					hash := sha256.Sum256([]byte(typeID + "|" + enum))
					base := typeID
					typeID = fmt.Sprintf("type:%s/wire/http/enum-%x", module, hash[:10])
					r.types[typeID] = row{"id": typeID, "moduleId": "module:" + module, "space": "wire", "kind": "enum", "baseTypeId": base, "values": values, "evidence": "native"}
				} else {
					r.incomplete["types"] = true
				}
			}
		}
		entity := row{
			"name": name, "typeId": typeID, "optional": optional, "nullable": nullable,
		}
		constraints := row{}
		for _, key := range []string{"minimum", "maximum", "minLength", "maxLength"} {
			raw := tag.Get(key)
			if number, err := strconv.ParseInt(raw, 10, 64); err == nil {
				id := key
				switch key {
				case "minimum":
					id = "min"
				case "maximum":
					id = "max"
				case "minLength", "maxLength":
					if number < 0 {
						continue
					}
				}
				constraints[id] = number
			} else if key == "minimum" || key == "maximum" {
				// Keep the authored decimal exactly. Huma represents its runtime
				// schema bound as float64, which can round this declaration.
				if irjson.IsDecimal(raw) {
					id := "min"
					if key == "maximum" {
						id = "max"
					}
					constraints[id] = raw
				}
			}
		}
		if space == "huma" || space == "parameters" {
			listType := fieldType
			for {
				pointer, ok := listType.Underlying().(*types.Pointer)
				if !ok {
					break
				}
				listType = pointer.Elem()
			}
			switch listType.Underlying().(type) {
			case *types.Array, *types.Slice:
				for _, key := range []struct{ tag, constraint string }{{"minItems", "minLength"}, {"maxItems", "maxLength"}} {
					if number, err := strconv.ParseInt(tag.Get(key.tag), 10, 64); err == nil && number >= 0 {
						constraints[key.constraint] = number
					}
				}
			}
		}
		if pattern := tag.Get("pattern"); pattern != "" {
			constraints["pattern"] = pattern
		}
		if len(constraints) > 0 {
			entity["constraints"] = constraints
		}
		if field.Pkg() != nil {
			setSource(entity, r.source(r.packages[field.Pkg().Path()], field.Pos()))
		}
		fields = append(fields, entity)
	}
	return fields
}

func standardControlType(t types.Type) bool {
	t = types.Unalias(t)
	if types.Identical(t, types.Universe.Lookup("error").Type()) {
		return true
	}
	named, ok := t.(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "context" && named.Obj().Name() == "Context"
}

func humaBodyType(t types.Type) types.Type {
	t = types.Unalias(t)
	if pointer, ok := t.(*types.Pointer); ok {
		t = pointer.Elem()
	}
	record, ok := t.Underlying().(*types.Struct)
	if !ok {
		return nil
	}
	for index := 0; index < record.NumFields(); index++ {
		field := record.Field(index)
		if field.Name() == "Body" && reflect.StructTag(record.Tag(index)).Get("json") != "-" {
			return field.Type()
		}
	}
	return nil
}

func humaParameter(tag reflect.StructTag) (string, string) {
	for _, location := range []string{"path", "query", "header", "cookie"} {
		if value := tag.Get(location); value != "" && value != "-" {
			name, _, _ := strings.Cut(value, ",")
			return name, location
		}
	}
	return "", ""
}

func humaEnum(t types.Type, enum string) ([]any, bool) {
	if pointer, ok := t.Underlying().(*types.Pointer); ok {
		t = pointer.Elem()
	}
	scalar, ok := t.Underlying().(*types.Basic)
	if !ok {
		return nil, false
	}
	var values []any
	for raw := range strings.SplitSeq(enum, ",") {
		var value any
		var err error
		switch {
		case scalar.Info()&types.IsString != 0:
			value = raw
		case scalar.Info()&types.IsBoolean != 0:
			value, err = strconv.ParseBool(raw)
		case scalar.Info()&types.IsUnsigned != 0:
			value, err = strconv.ParseUint(raw, 10, 64)
		case scalar.Info()&types.IsInteger != 0:
			value, err = strconv.ParseInt(raw, 10, 64)
		case scalar.Info()&types.IsFloat != 0:
			n, parseErr := strconv.ParseFloat(raw, 64)
			if math.IsNaN(n) || math.IsInf(n, 0) {
				return nil, false
			}
			value, err = n, parseErr
		default:
			return nil, false
		}
		if err != nil {
			return nil, false
		}
		if !slices.Contains(values, value) {
			values = append(values, value)
		}
	}
	return values, true
}

func (r *reader) humaInput(module string, t types.Type) string {
	if pointer, ok := t.Underlying().(*types.Pointer); ok {
		t = pointer.Elem()
	}
	record, ok := t.Underlying().(*types.Struct)
	if !ok {
		return ""
	}
	body := humaBodyType(t)
	for i := range record.NumFields() {
		field := record.Field(i)
		_, location := humaParameter(reflect.StructTag(record.Tag(i)))
		if field.Embedded() || field.Name() == "RawBody" || body != nil && location != "" {
			r.incomplete["types"] = true
		}
	}
	if body != nil {
		return r.describeType(module, "huma", body)
	}
	params := r.fields(module, "parameters", record)
	if len(params) == 0 {
		return ""
	}
	id := "type:" + module + "/wire/http/parameters/" + typeSuffix(t)
	r.types[id] = row{"id": id, "moduleId": "module:" + module, "space": "wire", "kind": "record", "fields": params, "evidence": "native"}
	return id
}
