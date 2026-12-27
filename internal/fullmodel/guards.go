package fullmodel

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var guardPath = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)
var invalidGuard = errors.New("invalid workflow guard shape or operands")

type guardValue struct {
	kind, expression string
	list             bool
}

type guardReader struct {
	types, keys map[string]row
	input       string
	nodes       int
}

func rejectNativeGuards(model row) error {
	for _, workflow := range rows(model, "workflows") {
		for _, edge := range rows(workflow, "edges") {
			if _, exists := edge["guard"]; exists {
				return errors.New("workflow guards are only supported in authored declarations")
			}
		}
	}
	return nil
}

func lowerWorkflowGuards(model row) error {
	index := func(section, key string) map[string]row {
		items := make(map[string]row)
		for _, item := range rows(model, section) {
			items[text(item, key)] = item
		}
		return items
	}
	types, keys, operations := index("types", "id"), index("configuration", "key"), index("operations", "id")
	for _, workflow := range rows(model, "workflows") {
		for i, edge := range rows(workflow, "edges") {
			raw, present := edge["guard"]
			if !present {
				continue
			}
			if _, present := edge["condition"]; present || text(edge, "on") != "condition" {
				return fmt.Errorf("workflow edge %d: guard requires on condition and no condition sibling", i+1)
			}
			parser := guardReader{types: types, keys: keys, input: text(operations[text(workflow, "operationId")], "inputTypeId")}
			resolved, err := parser.read(raw, 1)
			if err != nil {
				return fmt.Errorf("workflow edge %d: %w", i+1, err)
			}
			if resolved.kind != "bool" || resolved.list {
				return fmt.Errorf("workflow edge %d: guard must produce a boolean", i+1)
			}
			edge["condition"] = resolved.expression
			delete(edge, "guard")
		}
	}
	return nil
}

func (g *guardReader) read(raw any, depth int) (guardValue, error) {
	g.nodes++
	if depth > 16 || g.nodes > 128 {
		return guardValue{}, errors.New("workflow guard exceeds depth or node limit")
	}
	node, ok := raw.(row)
	if !ok {
		return guardValue{}, invalidGuard
	}
	if len(node) == 2 {
		switch text(node, "kind") {
		case "literal":
			switch value := node["value"].(type) {
			case string:
				return guardValue{kind: "string", expression: strconv.Quote(value)}, nil
			case bool:
				return guardValue{kind: "bool", expression: strconv.FormatBool(value)}, nil
			case int64:
				return guardValue{kind: "number", expression: strconv.FormatInt(value, 10)}, nil
			}
		case "config":
			key := text(node, "key")
			def := g.keys[key]
			kind := guardScalar(text(def, "type"))
			if key == "" || def == nil || def["sensitive"] == true || kind == "" {
				return guardValue{}, errors.New("workflow guard requires a known public scalar configuration key")
			}
			return guardValue{kind: kind, expression: "config(" + strconv.Quote(key) + ")"}, nil
		case "field":
			path := text(node, "path")
			if kind := g.field(path); kind != "" {
				return guardValue{kind: kind, expression: "input." + path}, nil
			}
			return guardValue{}, errors.New("workflow guard requires a known scalar input field")
		case "list":
			return g.readList(node["items"], depth)
		}
	}
	if len(node) == 3 && text(node, "kind") == "op" {
		return g.readOperator(text(node, "op"), node["args"], depth)
	}
	return guardValue{}, invalidGuard
}

func (g *guardReader) field(path string) string {
	if !guardPath.MatchString(path) {
		return ""
	}
	id := g.input
	for part := range strings.SplitSeq(path, ".") {
		record := g.unwrap(id)
		if text(record, "kind") != "record" {
			return ""
		}
		id = ""
		for _, field := range rows(record, "fields") {
			if text(field, "name") == part {
				id = text(field, "typeId")
				break
			}
		}
	}
	result := g.unwrap(id)
	switch text(result, "kind") {
	case "scalar":
		return guardScalar(text(result, "representation"))
	case "enum", "literal":
		values, _ := result["values"].([]any)
		kind := ""
		for _, value := range values {
			var current string
			switch value.(type) {
			case string:
				current = "string"
			case bool:
				current = "bool"
			case int64, float64:
				current = "number"
			}
			if current == "" || kind != "" && kind != current {
				return ""
			}
			kind = current
		}
		return kind
	}
	return ""
}

func (g *guardReader) unwrap(id string) row {
	for hops := 0; id != "" && hops < len(g.types); hops++ {
		entry := g.types[id]
		switch text(entry, "kind") {
		case "alias", "reference":
			id = text(entry, "baseTypeId")
		default:
			return entry
		}
	}
	return nil
}

func guardScalar(name string) string {
	switch name {
	case "string", "enum", "provider":
		return "string"
	case "bool", "boolean":
		return "bool"
	case "number", "integer", "bigint", "byte", "rune", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64":
		return "number"
	}
	return ""
}

func (g *guardReader) readList(raw any, depth int) (guardValue, error) {
	items, ok := raw.([]any)
	if !ok || len(items) < 1 || len(items) > 32 {
		return guardValue{}, invalidGuard
	}
	kind := ""
	expressions := make([]string, 0, len(items))
	for _, item := range items {
		value, err := g.read(item, depth+1)
		if err != nil {
			return guardValue{}, err
		}
		if value.list || kind != "" && kind != value.kind {
			return guardValue{}, invalidGuard
		}
		kind = value.kind
		expressions = append(expressions, value.expression)
	}
	return guardValue{kind: kind, expression: "[" + strings.Join(expressions, ", ") + "]", list: true}, nil
}

func (g *guardReader) readOperator(op string, raw any, depth int) (guardValue, error) {
	args, ok := raw.([]any)
	arity := map[string]int{"eq": 2, "ne": 2, "lt": 2, "lte": 2, "gt": 2, "gte": 2, "add": 2, "sub": 2, "mul": 2, "div": 2,
		"and": 2, "or": 2, "concat": 2, "startsWith": 2, "contains": 2, "not": 1, "length": 1, "if": 3}[op]
	if !ok || arity == 0 || len(args) != arity {
		return guardValue{}, invalidGuard
	}
	values := make([]guardValue, arity)
	expressions := make([]string, arity)
	for i, arg := range args {
		value, err := g.read(arg, depth+1)
		if err != nil {
			return guardValue{}, err
		}
		if value.list && (op != "contains" || i != 0) {
			return guardValue{}, invalidGuard
		}
		values[i], expressions[i] = value, value.expression
	}
	first := values[0]
	result := ""
	symbol := ""
	switch op {
	case "not":
		if first.kind == "bool" {
			return guardValue{kind: "bool", expression: "(!" + first.expression + ")"}, nil
		}
	case "length":
		if first.kind == "string" {
			result = "number"
		}
	case "if":
		if first.kind == "bool" && values[1].kind == values[2].kind {
			return guardValue{kind: values[1].kind, expression: "(" + expressions[0] + " ? " + expressions[1] + " : " + expressions[2] + ")"}, nil
		}
	default:
		second := values[1]
		if first.kind != second.kind {
			return guardValue{}, invalidGuard
		}
		switch op {
		case "eq", "ne":
			result = "bool"
			symbol = map[string]string{"eq": "==", "ne": "!="}[op]
		case "lt", "lte", "gt", "gte":
			if first.kind == "string" || first.kind == "number" {
				result = "bool"
				symbol = map[string]string{"lt": "<", "lte": "<=", "gt": ">", "gte": ">="}[op]
			}
		case "add", "sub", "mul", "div":
			if first.kind == "number" {
				result = "number"
				symbol = map[string]string{"add": "+", "sub": "-", "mul": "*", "div": "/"}[op]
			}
		case "and", "or":
			if first.kind == "bool" {
				result = "bool"
				symbol = map[string]string{"and": "&&", "or": "||"}[op]
			}
		case "concat":
			if first.kind == "string" {
				result = "string"
			}
		case "startsWith", "contains":
			if first.kind == "string" || first.list && op == "contains" {
				result = "bool"
			}
		}
	}
	if result == "" {
		return guardValue{}, invalidGuard
	}
	if symbol != "" {
		return guardValue{kind: result, expression: "(" + strings.Join(expressions, " "+symbol+" ") + ")"}, nil
	}
	return guardValue{kind: result, expression: "(" + op + "(" + strings.Join(expressions, ", ") + "))"}, nil
}
