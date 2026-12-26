package modelquery

import (
	"maps"
	"reflect"
	"slices"
	"strings"
)

type Difference struct {
	Section  string `json:"section"`
	ID       string `json:"id"`
	Change   string `json:"change"`
	Breaking bool   `json:"breaking"`
}

type Diff struct {
	Breaking bool         `json:"breaking"`
	Changes  []Difference `json:"changes"`
}

func Compare(base, current Record) Diff {
	result := Diff{Changes: []Difference{}}
	before, after := Build(base), Build(current)
	add := func(section, id, change string, breaking bool) {
		result.Breaking = result.Breaking || breaking
		result.Changes = append(result.Changes, Difference{section, id, change, breaking})
	}
	for _, node := range before.Graph.Nodes {
		old, next := before.Items[node.ID], after.Items[node.ID]
		switch node.Section {
		case "operations", "routes", "tools":
			if next == nil {
				add("wire", node.ID, "removed public contract", true)
				continue
			}
			for _, key := range []string{"path", "name", "method", "permissions"} {
				if !reflect.DeepEqual(old[key], next[key]) {
					add("wire", node.ID, "changed "+key, true)
				}
			}
			if !reflect.DeepEqual(retryPolicies(old), retryPolicies(next)) {
				add("retry", node.ID, "changed retry or deadline policy", false)
			}
			for _, field := range []string{"inputTypeId", "outputTypeId"} {
				context := wireComparison{
					before: before.Items, after: after.Items,
					request: field == "inputTypeId", accepts: enumConsumers(base, node.ID, old),
					seen:   map[typePair]bool{},
					report: func(change string, breaking bool) { add("wire", node.ID, change, breaking) },
				}
				context.compare(Text(old, field), Text(next, field), strings.TrimSuffix(field, "TypeId"))
			}
		case "configuration":
			if next == nil {
				add("configuration", node.ID, "removed configuration key", true)
				continue
			}
			required := next["required"] == true && next["default"] == nil && (old["required"] != true || old["default"] != nil)
			for _, key := range []string{"type", "required", "sensitive", "lifecycle", "default", "min", "max", "when", "values", "aliases"} {
				if !reflect.DeepEqual(old[key], next[key]) {
					add("configuration", node.ID, "changed "+key, required || key == "type")
				}
			}
		case "storage":
			compareStorage(add, node.ID, old, next)
		case "workflows", "links":
			if next != nil && !reflect.DeepEqual(retryPolicies(old), retryPolicies(next)) {
				add("retry", node.ID, "changed retry or deadline policy", false)
			}
		}
	}
	for _, node := range after.Graph.Nodes {
		if before.Items[node.ID] != nil {
			continue
		}
		item := after.Items[node.ID]
		switch node.Section {
		case "configuration":
			add("configuration", node.ID, "added configuration key", item["required"] == true && item["default"] == nil)
		case "operations", "routes", "tools":
			add("wire", node.ID, "added public contract", false)
		case "storage":
			compareStorage(add, node.ID, nil, item)
		}
	}
	slices.SortStableFunc(result.Changes, func(a, b Difference) int {
		if a.Section != b.Section {
			return strings.Compare(a.Section, b.Section)
		}
		if a.ID != b.ID {
			return strings.Compare(a.ID, b.ID)
		}
		return strings.Compare(a.Change, b.Change)
	})
	return result
}

type typePair struct{ old, next string }

type wireComparison struct {
	before, after map[string]Record
	request       bool
	accepts       [][]any
	seen          map[typePair]bool
	report        func(string, bool)
}

func (context wireComparison) compare(oldID, nextID, path string) {
	pair := typePair{oldID, nextID}
	if context.seen[pair] {
		return
	}
	context.seen[pair] = true
	defer delete(context.seen, pair)
	old, next := context.before[oldID], context.after[nextID]
	if old == nil || next == nil {
		if old != nil || next != nil {
			context.report(path+" type added or removed", true)
		}
		return
	}
	for _, key := range []string{"kind", "representation", "format"} {
		if !reflect.DeepEqual(old[key], next[key]) {
			context.report(path+" changed "+key, true)
		}
	}
	context.constraints(old, next, path)
	context.union(old, next, path)
	if old["nullable"] != next["nullable"] {
		breaking := context.request && old["nullable"] == true || !context.request && next["nullable"] == true
		context.report(path+" changed nullability", breaking)
	}
	oldValues, _ := old["values"].([]any)
	newValues, _ := next["values"].([]any)
	for _, value := range oldValues {
		if !containsValue(newValues, value) {
			context.report(path+" removed enum value", context.request)
		}
	}
	for _, value := range newValues {
		if containsValue(oldValues, value) {
			continue
		}
		breaking := false
		for _, consumer := range context.accepts {
			if !containsValue(consumer, value) {
				breaking = true
			}
		}
		context.report(path+" added enum value", !context.request && breaking)
	}
	for _, key := range []string{"baseTypeId", "keyTypeId", "elementTypeId"} {
		context.compare(Text(old, key), Text(next, key), path+"."+key)
	}
	beforeFields, afterFields := keyed(Rows(old, "fields"), "name"), keyed(Rows(next, "fields"), "name")
	for _, name := range slices.Sorted(maps.Keys(beforeFields)) {
		prior, following := beforeFields[name], afterFields[name]
		field := path + "." + name
		if following == nil {
			context.report(field+" removed", !context.request)
			continue
		}
		if prior["optional"] != following["optional"] {
			breaking := context.request && following["optional"] != true || !context.request && following["optional"] == true
			context.report(field+" changed optionality", breaking)
		}
		if prior["nullable"] != following["nullable"] {
			breaking := context.request && following["nullable"] != true || !context.request && following["nullable"] == true
			context.report(field+" changed nullability", breaking)
		}
		context.constraints(prior, following, field)
		context.compare(Text(prior, "typeId"), Text(following, "typeId"), field)
	}
	for _, name := range slices.Sorted(maps.Keys(afterFields)) {
		if beforeFields[name] == nil {
			context.report(path+"."+name+" added", context.request && afterFields[name]["optional"] != true)
		}
	}
}

func (context wireComparison) union(old, next Record, path string) {
	if Text(old, "kind") != "union" || Text(next, "kind") != "union" {
		return
	}
	before, after := stringList(old, "memberTypeIds"), stringList(next, "memberTypeIds")
	for _, member := range before {
		if !slices.Contains(after, member) {
			context.report(path+" removed union member", context.request)
		} else {
			context.compare(member, member, path+"."+member)
		}
	}
	for _, member := range after {
		if !slices.Contains(before, member) {
			context.report(path+" added union member", !context.request)
		}
	}
}

func (context wireComparison) constraints(old, next Record, path string) {
	prior, _ := old["constraints"].(Record)
	following, _ := next["constraints"].(Record)
	if reflect.DeepEqual(prior, following) || len(prior)+len(following) == 0 {
		return
	}
	keys := map[string]bool{}
	for key := range prior {
		keys[key] = true
	}
	for key := range following {
		keys[key] = true
	}
	breaking := false
	for key := range keys {
		a, b := prior[key], following[key]
		if reflect.DeepEqual(a, b) {
			continue
		}
		var tighter bool
		switch {
		case a == nil:
			tighter = true
		case b == nil:
			tighter = false
		case strings.HasPrefix(key, "min") || strings.HasPrefix(key, "max"):
			number := func(value any) float64 {
				switch n := value.(type) {
				case int64:
					return float64(n)
				case float64:
					return n
				default:
					return 0
				}
			}
			tighter = number(b) > number(a)
			if strings.HasPrefix(key, "max") {
				tighter = number(b) < number(a)
			}
		default:
			breaking = true
			continue
		}
		breaking = breaking || tighter == context.request
	}
	context.report(path+" changed constraints", breaking)
}

func containsValue(values []any, wanted any) bool {
	return slices.ContainsFunc(values, func(value any) bool { return reflect.DeepEqual(value, wanted) })
}

func keyed(records []Record, key string) map[string]Record {
	index := make(map[string]Record, len(records))
	for _, record := range records {
		index[Text(record, key)] = record
	}
	return index
}

func enumConsumers(model Record, id string, record Record) [][]any {
	var accepts [][]any
	operation := Text(record, "operationId")
	for _, link := range Rows(model, "links") {
		if Text(link, "fromId") == id || Text(link, "fromId") == operation ||
			(Text(link, "toService") == Text(model, "name") && (Text(link, "toId") == id || Text(link, "toId") == operation)) {
			if values, ok := link["accepts"].([]any); ok {
				accepts = append(accepts, values)
			}
		}
	}
	return accepts
}

func compareStorage(add func(string, string, string, bool), id string, old, next Record) {
	if next == nil {
		add("storage", id, "removed storage contract", true)
		return
	}
	if old == nil {
		add("storage", id, "added storage contract", false)
	} else {
		for _, key := range []string{"key", "scope", "guarantees", "consistency", "recordTypeId", "atomicWith"} {
			if !reflect.DeepEqual(old[key], next[key]) {
				add("storage", id, "changed "+key, true)
			}
		}
	}
	before := keyed(Rows(old, "implementations"), "providerId")
	after := keyed(Rows(next, "implementations"), "providerId")
	for provider, item := range before {
		following := after[provider]
		if following == nil {
			add("storage", id, "removed implementation "+provider, true)
			continue
		}
		for _, key := range []string{"engine", "object", "recordTypeId", "indexes"} {
			if !reflect.DeepEqual(item[key], following[key]) {
				add("storage", id, "changed "+provider+" "+key, true)
			}
		}
	}
	for provider, item := range after {
		previous := keyed(Rows(before[provider], "migrations"), "id")
		following := keyed(Rows(item, "migrations"), "id")
		for migration, record := range following {
			if original := previous[migration]; original == nil && record["destructive"] == true {
				add("storage", id, "added destructive migration "+migration, true)
			} else if original != nil && !reflect.DeepEqual(original["checksum"], record["checksum"]) {
				add("storage", id, "changed migration checksum "+migration, true)
			}
		}
		for migration := range previous {
			if following[migration] == nil {
				add("storage", id, "removed migration "+migration, true)
			}
		}
	}
}

func retryPolicies(item Record) Record {
	out := Record{"retry": item["retry"], "timeoutMs": item["timeoutMs"]}
	for _, step := range Rows(item, "steps") {
		if step["retry"] != nil || step["timeoutMs"] != nil {
			out[Text(step, "id")] = Record{"retry": step["retry"], "timeoutMs": step["timeoutMs"]}
		}
	}
	return out
}
