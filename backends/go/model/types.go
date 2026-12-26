package model

import (
	"crypto/sha256"
	"fmt"
	"go/types"
	"reflect"
	"regexp"
	"strconv"
	"strings"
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
	if r.types[id] != nil {
		return id
	}
	entity := row{
		"id": id, "moduleId": "module:" + module, "space": space, "kind": "opaque",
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
		if named.TypeArgs().Len() > 0 && space != "wire" {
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
		if space == "wire" {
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
		nullable := false
		switch field.Type().Underlying().(type) {
		case *types.Pointer, *types.Slice, *types.Map, *types.Interface:
			nullable = true
		}
		entity := row{
			"name": name, "typeId": r.describeType(module, space, field.Type()), "optional": optional, "nullable": nullable,
		}
		constraints := row{}
		for _, key := range []string{"minimum", "maximum", "minLength", "maxLength"} {
			if number, err := strconv.ParseInt(tag.Get(key), 10, 64); err == nil {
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
