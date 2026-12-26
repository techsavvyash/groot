package modelquery

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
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
	return compare(base, current, Rows(base, "links"))
}

// CompareWorkspaces compares services by application name and evaluates
// output enum changes against consumer links from every baseline service.
func CompareWorkspaces(base, current Workspace) Diff {
	oldServices, newServices := map[string]Record{}, map[string]Record{}
	var links []Record
	for _, service := range base.Services {
		oldServices[Text(service.Model, "name")] = service.Model
		links = append(links, Rows(service.Model, "links")...)
	}
	for _, service := range current.Services {
		newServices[Text(service.Model, "name")] = service.Model
	}
	result := Diff{Changes: []Difference{}}
	for _, name := range slices.Sorted(maps.Keys(oldServices)) {
		if newServices[name] == nil {
			result.Changes = append(result.Changes, Difference{"services", name, "removed workspace service", true})
			result.Breaking = true
			continue
		}
		diff := compare(oldServices[name], newServices[name], links)
		for _, difference := range diff.Changes {
			difference.ID = name + "/" + difference.ID
			result.Changes = append(result.Changes, difference)
		}
		result.Breaking = result.Breaking || diff.Breaking
	}
	for _, name := range slices.Sorted(maps.Keys(newServices)) {
		if oldServices[name] == nil {
			result.Changes = append(result.Changes, Difference{"services", name, "added workspace service", false})
		}
	}
	return result
}

func compare(base, current Record, incoming []Record) Diff {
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
			for _, key := range []string{"path", "name", "method", "permissions", "status", "contractVersion", "hostId", "errorIds"} {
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
					request: field == "inputTypeId", accepts: enumConsumers(Text(base, "name"), incoming, node.ID, old),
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
			required := needsValue(next) && (!needsValue(old) ||
				!reflect.DeepEqual(old["when"], next["when"]) && (old["when"] != nil || next["when"] == nil))
			if next["when"] != nil && needsValue(next) && (!needsValue(old) || old["when"] != nil) && (!needsValue(old) || !conditionDefaults(before, old)) && conditionDefaults(after, next) {
				add("configuration", node.ID, "selector default now requires this key", true)
			}
			for _, key := range []string{"type", "required", "sensitive", "lifecycle", "default", "min", "max", "when", "values", "aliases"} {
				if !reflect.DeepEqual(old[key], next[key]) {
					add("configuration", node.ID, "changed "+key, required && slices.Contains([]string{"required", "default", "when"}, key) || breakingConfigChange(key, old, next))
				}
			}
		case "storage":
			compareStorage(add, node.ID, old, next)
		case "hosts":
			if old["enabled"] == true && (next == nil || next["enabled"] != true || Text(old, "transport") != Text(next, "transport")) {
				add("wire", node.ID, "withdrew an enabled host", true)
			}
		case "events":
			if next == nil {
				add("events", node.ID, "removed event contract", true)
				continue
			}
			for _, key := range []string{"name", "version", "channel", "delivery"} {
				if !reflect.DeepEqual(old[key], next[key]) {
					add("events", node.ID, "changed "+key, true)
				}
			}
			context := wireComparison{before: before.Items, after: after.Items,
				accepts: enumConsumers(Text(base, "name"), incoming, node.ID, old), seen: map[typePair]bool{},
				report: func(change string, breaking bool) { add("events", node.ID, change, breaking) }}
			context.compare(Text(old, "payloadTypeId"), Text(next, "payloadTypeId"), "payload")
		case "errors":
			if next == nil {
				add("errors", node.ID, "removed declared error", true)
				continue
			}
			for _, key := range []string{"code", "category", "status", "outcome", "retryable"} {
				if !reflect.DeepEqual(old[key], next[key]) {
					add("errors", node.ID, "changed "+key, true)
				}
			}
		case "links", "workflows":
			if node.Section == "links" {
				if next == nil {
					add("links", node.ID, "removed declared link", true)
					continue
				}
				for _, key := range []string{"fromId", "toService", "toId", "transport", "queue", "contractVersion", "accepts"} {
					if !reflect.DeepEqual(old[key], next[key]) {
						add("links", node.ID, "changed "+key, true)
					}
				}
			}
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
		case "events", "errors", "links":
			add(node.Section, node.ID, "added declared contract", false)
		case "hosts":
			if item["enabled"] == true {
				add("wire", node.ID, "added enabled host", false)
			}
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
	for _, key := range []string{"kind", "representation", "format", "discriminator"} {
		if !reflect.DeepEqual(old[key], next[key]) {
			context.report(path+" changed "+key, true)
		}
	}
	context.constraints(old, next, path)
	context.members(old, next, path)
	context.sequence(old, next, path, "argumentTypeIds")
	if old["nullable"] != next["nullable"] {
		breaking := context.request && old["nullable"] == true || !context.request && next["nullable"] == true
		context.report(path+" changed nullability", breaking)
	}
	oldValues, _ := old["values"].([]any)
	newValues, _ := next["values"].([]any)
	if Text(old, "kind") == "literal" && Text(next, "kind") == "literal" && !reflect.DeepEqual(oldValues, newValues) {
		context.report(path+" changed literal value", true)
	}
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
	for _, key := range []string{"baseTypeId", "keyTypeId", "elementTypeId", "successTypeId", "errorTypeId"} {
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

func (context wireComparison) members(old, next Record, path string) {
	kind := Text(old, "kind")
	if kind != Text(next, "kind") {
		return
	}
	if kind == "tuple" {
		context.sequence(old, next, path, "memberTypeIds")
		return
	}
	if kind != "union" && kind != "discriminatedUnion" && kind != "intersection" {
		return
	}
	before, after := stringList(old, "memberTypeIds"), stringList(next, "memberTypeIds")
	intersection := kind == "intersection"
	for _, member := range before {
		if !slices.Contains(after, member) {
			context.report(path+" removed "+kind+" member", context.request != intersection)
		} else {
			context.compare(member, member, path+"."+member)
		}
	}
	for _, member := range after {
		if !slices.Contains(before, member) {
			context.report(path+" added "+kind+" member", context.request == intersection)
		}
	}
}

func (context wireComparison) sequence(old, next Record, path, key string) {
	before, after := stringList(old, key), stringList(next, key)
	kind := "generic arguments"
	if key == "memberTypeIds" {
		kind = "tuple members"
	}
	if len(before) != len(after) {
		context.report(path+" changed number of "+kind, true)
	}
	if !slices.Equal(before, after) && len(before) == len(after) {
		left, right := slices.Clone(before), slices.Clone(after)
		slices.Sort(left)
		slices.Sort(right)
		if slices.Equal(left, right) {
			context.report(path+" reordered "+kind, true)
		}
	}
	for i := range min(len(before), len(after)) {
		context.compare(before[i], after[i], fmt.Sprintf("%s[%d]", path, i))
	}
}

func exactNumber(value any) (*big.Rat, bool) {
	switch number := value.(type) {
	case int:
		return new(big.Rat).SetInt64(int64(number)), true
	case int64:
		return new(big.Rat).SetInt64(number), true
	case json.Number:
		return new(big.Rat).SetString(string(number))
	case string:
		return new(big.Rat).SetString(number)
	case float64:
		rat := new(big.Rat).SetFloat64(number)
		return rat, rat != nil
	default:
		return nil, false
	}
}

func breakingConfigChange(key string, old, next Record) bool {
	switch key {
	case "type":
		return true
	case "aliases", "values":
		before, after := stringList(old, key), stringList(next, key)
		return slices.ContainsFunc(before, func(value string) bool { return !slices.Contains(after, value) })
	case "min", "max":
		a, aok := exactNumber(old[key])
		b, bok := exactNumber(next[key])
		if !bok {
			return false
		}
		if !aok {
			return true
		}
		comparison := b.Cmp(a)
		return key == "min" && comparison > 0 || key == "max" && comparison < 0
	}
	return false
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
			prior, priorOK := exactNumber(a)
			following, followingOK := exactNumber(b)
			if !priorOK || !followingOK {
				breaking = true
				continue
			}
			comparison := following.Cmp(prior)
			if comparison == 0 {
				continue
			}
			tighter = comparison > 0
			if strings.HasPrefix(key, "max") {
				tighter = comparison < 0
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

func needsValue(definition Record) bool {
	return definition["required"] == true && definition["default"] == nil
}

func conditionDefaults(index Index, definition Record) bool {
	condition, _ := definition["when"].(Record)
	if condition == nil {
		return false
	}
	value, ok := index.Items["config:"+Text(condition, "key")]["default"].(string)
	return ok && value == Text(condition, "equals")
}

func enumConsumers(service string, links []Record, id string, record Record) [][]any {
	var accepts [][]any
	operation := Text(record, "operationId")
	for _, link := range links {
		target := Text(link, "toId")
		if service == "" || Text(link, "toService") != service || target != id && (operation == "" || target != operation) {
			continue
		}
		transport := Text(link, "transport")
		if strings.HasPrefix(id, "route:") && transport != "" && transport != "http" ||
			strings.HasPrefix(id, "tool:") && transport != "" && transport != "mcp" {
			continue
		}
		if values, ok := link["accepts"].([]any); ok {
			accepts = append(accepts, values)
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
