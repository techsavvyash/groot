package modelquery

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/irjson"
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
	registrations := map[string][]Node{}
	for _, node := range before.Graph.Nodes {
		if node.Section == "routes" || node.Section == "tools" {
			operation := Text(before.Items[node.ID], "operationId")
			registrations[operation] = append(registrations[operation], node)
		}
	}
	add := func(section, id, change string, breaking bool) {
		result.Breaking = result.Breaking || breaking
		result.Changes = append(result.Changes, Difference{section, id, change, breaking})
	}
	compareAddressDefaults(add, before, after)
	compareArchitecture(add, before, after)
	compareAnalysis(add, base, current)
	for _, node := range before.Graph.Nodes {
		old, next := before.Items[node.ID], after.Items[node.ID]
		switch node.Section {
		case "operations", "routes", "tools":
			if next == nil {
				add("wire", node.ID, "removed public contract", true)
				continue
			}
			if Text(old, "moduleId") != Text(next, "moduleId") {
				add("architecture", node.ID, "changed owner", false)
			}
			if Text(old, "kind") != Text(next, "kind") {
				add("behavior", node.ID, "changed operation kind", false)
			}
			if !equalStringSet(old, next, "portIds") {
				add("architecture", node.ID, "changed operation ports", false)
			}
			for _, key := range []string{"path", "name", "method", "status", "contractVersion", "hostId", "operationId"} {
				if !reflect.DeepEqual(old[key], next[key]) {
					add("wire", node.ID, "changed "+key, true)
				}
			}
			for _, key := range []string{"permissions", "errorIds"} {
				if !equalStringSet(old, next, key) {
					add("wire", node.ID, "changed "+key, true)
				}
			}
			for _, key := range []string{"idempotent", "readOnly"} {
				if (old[key] == true) != (next[key] == true) {
					add("behavior", node.ID, "changed "+key+" guarantee", old[key] == true)
				}
			}
			if !reflect.DeepEqual(old["middleware"], next["middleware"]) {
				add("behavior", node.ID, "changed middleware", false)
			}
			if !reflect.DeepEqual(retryPolicies(old), retryPolicies(next)) {
				add("retry", node.ID, "changed retry or deadline policy", false)
			}
			outputConsumers := wireEnumConsumers(Text(base, "name"), incoming, node, before, registrations)
			for _, field := range []string{"inputTypeId", "outputTypeId"} {
				context := wireComparison{
					before: before.Items, after: after.Items,
					request: field == "inputTypeId", accepts: outputConsumers,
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
			for _, key := range []string{"type", "required", "sensitive", "lifecycle", "default", "min", "max", "when"} {
				if !reflect.DeepEqual(old[key], next[key]) {
					add("configuration", node.ID, "changed "+key, required && slices.Contains([]string{"required", "default", "when"}, key) || breakingConfigChange(key, old, next))
				}
			}
			for _, key := range []string{"values", "aliases"} {
				if !equalStringSet(old, next, key) {
					add("configuration", node.ID, "changed "+key, breakingConfigChange(key, old, next))
				}
			}
		case "storage":
			compareStorage(add, node.ID, old, next, before.Items, after.Items)
		case "hosts":
			if old["enabled"] == true && (next == nil || next["enabled"] != true || Text(old, "transport") != Text(next, "transport")) {
				add("wire", node.ID, "withdrew an enabled host", true)
			} else if old["enabled"] != true && next["enabled"] == true {
				add("wire", node.ID, "enabled host", false)
			}
			if next != nil {
				for _, key := range []string{"middleware", "profile", "health", "graceMs"} {
					if !reflect.DeepEqual(old[key], next[key]) {
						add("operational", node.ID, "changed "+key, false)
					}
				}
			}
		case "telemetry":
			if next == nil {
				add("operational", node.ID, "removed instrument", false)
				continue
			}
			if Text(old, "name") != Text(next, "name") || Text(old, "kind") != Text(next, "kind") ||
				Text(old, "unit") != Text(next, "unit") || !equalStringSet(old, next, "attributes") ||
				!equalStringSet(old, next, "operationIds") {
				add("operational", node.ID, "changed instrument", false)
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
			if !reflect.DeepEqual(old["producerId"], next["producerId"]) {
				add("events", node.ID, "changed producer", false)
			}
			oldConsumers, newConsumers := stringList(old, "consumers"), stringList(next, "consumers")
			for _, consumer := range oldConsumers {
				if !slices.Contains(newConsumers, consumer) {
					add("events", node.ID, "removed consumer "+consumer, true)
				}
			}
			for _, consumer := range newConsumers {
				if !slices.Contains(oldConsumers, consumer) {
					add("events", node.ID, "added consumer "+consumer, false)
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
			for _, key := range []string{"code", "category", "status", "outcome", "retryable", "details"} {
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
				for _, key := range []string{"fromId", "toService", "toId", "transport", "queue", "contractVersion"} {
					if !reflect.DeepEqual(old[key], next[key]) {
						add("links", node.ID, "changed "+key, true)
					}
				}
				if !equalScalarSet(old["accepts"], next["accepts"]) {
					add("links", node.ID, "changed accepts", true)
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
		case "telemetry":
			add("operational", node.ID, "added instrument", false)
		case "hosts":
			if item["enabled"] == true {
				add("wire", node.ID, "added enabled host", false)
			}
		case "storage":
			compareStorage(add, node.ID, nil, item, before.Items, after.Items)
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

func equalStringSet(old, next Record, key string) bool {
	a, b := stringList(old, key), stringList(next, key)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// Preserve scalar types and the distinction between an omitted declaration
// and an explicit list. The IR schema requires unique scalar members.
func equalScalarSet(left, right any) bool {
	a, aok := left.([]any)
	b, bok := right.([]any)
	if !aok || !bok {
		return reflect.DeepEqual(left, right)
	}
	if len(a) != len(b) {
		return false
	}
	counts := make(map[any]int, len(a))
	for _, value := range a {
		if value != nil && !reflect.ValueOf(value).Comparable() {
			return reflect.DeepEqual(left, right)
		}
		counts[value]++
	}
	for _, value := range b {
		if value != nil && !reflect.ValueOf(value).Comparable() {
			return reflect.DeepEqual(left, right)
		}
		if counts[value] == 0 {
			return false
		}
		counts[value]--
	}
	return true
}

// Index declaration order is irrelevant, but index fields and duplicate
// declarations remain significant. Compare full records as a multiset.
func equalIndexSet(left, right any) bool {
	a, aok := left.([]any)
	b, bok := right.([]any)
	if !aok || !bok {
		return reflect.DeepEqual(left, right)
	}
	if len(a) != len(b) {
		return false
	}
	groups := make(map[string][]any, len(a))
	for _, item := range a {
		data, err := json.Marshal(item)
		if err != nil {
			return reflect.DeepEqual(left, right)
		}
		key := string(data)
		groups[key] = append(groups[key], item)
	}
	for _, item := range b {
		data, err := json.Marshal(item)
		if err != nil {
			return reflect.DeepEqual(left, right)
		}
		key := string(data)
		group := groups[key]
		index := slices.IndexFunc(group, func(candidate any) bool { return reflect.DeepEqual(candidate, item) })
		if index < 0 {
			return false
		}
		groups[key] = append(group[:index:index], group[index+1:]...)
	}
	return true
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
	// Each root and direction owns a separate comparison. Keep completed
	// pairs here too: a shared child can be reached by exponentially many
	// paths. Report its definition once, at the first deterministic path.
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
	if (old["nullable"] == true) != (next["nullable"] == true) {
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
			// Groot's closed HTTP and MCP inputs reject an old caller that
			// supplies this field, even if that caller could have omitted it.
			context.report(field+" removed", true)
			continue
		}
		if (prior["optional"] == true) != (following["optional"] == true) {
			breaking := context.request && following["optional"] != true || !context.request && following["optional"] == true
			context.report(field+" changed optionality", breaking)
		}
		if (prior["nullable"] == true) != (following["nullable"] == true) {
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

func breakingConfigChange(key string, old, next Record) bool {
	switch key {
	case "type":
		return true
	case "aliases", "values":
		before, after := stringList(old, key), stringList(next, key)
		return slices.ContainsFunc(before, func(value string) bool { return !slices.Contains(after, value) })
	case "min", "max":
		if next[key] == nil {
			return false
		}
		comparison, ok := irjson.CompareNumbers(next[key], old[key])
		if !ok {
			return true
		}
		return key == "min" && comparison > 0 || key == "max" && comparison < 0
	}
	return false
}

func (context wireComparison) constraints(old, next Record, path string) {
	narrows, widens := constraintChanges(old, next)
	if narrows || widens {
		context.report(path+" changed constraints", context.request && narrows || !context.request && widens)
	}
}

// Compare accepted values independently of whether the caller is reading
// a request, a response or a storage shape. A change can do both.
func constraintChanges(old, next Record) (narrows, widens bool) {
	prior, _ := old["constraints"].(Record)
	following, _ := next["constraints"].(Record)
	if reflect.DeepEqual(prior, following) || len(prior)+len(following) == 0 {
		return false, false
	}
	keys := map[string]bool{}
	for key := range prior {
		keys[key] = true
	}
	for key := range following {
		keys[key] = true
	}
	atMostOne := func(constraints Record) bool {
		cmp, ok := irjson.CompareNumbers(constraints["maxLength"], 1)
		return ok && cmp <= 0
	}
	for key := range keys {
		a, b := prior[key], following[key]
		if reflect.DeepEqual(a, b) {
			continue
		}
		if key == "minLength" {
			if a == nil {
				a = 0
			}
			if b == nil {
				b = 0
			}
		}
		var tighter bool
		switch {
		case key == "unique":
			// Only lengths allowed by both contracts can witness a
			// uniqueness change. Other lengths are covered by maxLength.
			if (a == true) == (b == true) || atMostOne(prior) || atMostOne(following) {
				continue
			}
			tighter = b == true
		case a == nil:
			tighter = true
		case b == nil:
			tighter = false
		case strings.HasPrefix(key, "min") || strings.HasPrefix(key, "max"):
			comparison, ok := irjson.CompareNumbers(b, a)
			if !ok {
				return true, true
			}
			if comparison == 0 {
				continue
			}
			tighter = comparison > 0
			if strings.HasPrefix(key, "max") {
				tighter = comparison < 0
			}

		default:
			return true, true
		}
		narrows = narrows || tighter
		widens = widens || !tighter
	}
	return narrows, widens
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

func wireEnumConsumers(service string, links []Record, node Node, index Index, registrations map[string][]Node) [][]any {
	operation := Text(index.Items[node.ID], "operationId")
	if node.Section == "operations" {
		operation = node.ID
	}
	exposed := registrations[operation]
	if node.Section == "operations" && len(exposed) == 0 {
		// Older and partial snapshots can carry operation-level contracts only.
		return enumConsumers(service, links, node.ID, index.Items[node.ID])
	}
	var accepts [][]any
	for _, link := range links {
		values, declared := link["accepts"].([]any)
		if !declared || service == "" || Text(link, "toService") != service || Text(link, "toId") != operation {
			continue
		}
		for _, registration := range exposed {
			record := index.Items[registration.ID]
			if node.Section == "operations" {
				// An explicit wire output is compared at its registration.
				if Text(record, "outputTypeId") != "" {
					continue
				}
			} else if registration.ID != node.ID {
				continue
			}
			transport := "http"
			if registration.Section == "tools" {
				transport = "mcp"
			}
			if matchesWorkspaceRegistration(link, record, index, transport) {
				accepts = append(accepts, values)
				break
			}
		}
	}
	return accepts
}

func enumConsumers(service string, links []Record, id string, record Record) [][]any {
	var accepts [][]any
	for _, link := range links {
		target, transport := Text(link, "toId"), Text(link, "transport")
		if service == "" || Text(link, "toService") != service {
			continue
		}
		if strings.HasPrefix(id, "event:") {
			if transport != "queue" && transport != "event" {
				continue
			}
			if target != id && !(transport == "queue" && slices.Contains(stringList(record, "consumers"), target)) {
				continue
			}
			queue, channel, version := Text(link, "queue"), Text(record, "channel"), Text(link, "contractVersion")
			if transport == "queue" && (queue == "" || channel == "") || queue != "" && channel != queue || version != "" && !compatibleContractVersion(version, Text(record, "version")) {
				continue
			}
		} else if target != id || transport != "" && transport != "http" && transport != "mcp" {
			continue
		}
		if values, ok := link["accepts"].([]any); ok {
			accepts = append(accepts, values)
		}
	}
	return accepts
}

func compareStorage(add func(string, string, string, bool), id string, old, next Record, oldTypes, newTypes map[string]Record) {
	if next == nil {
		add("storage", id, "removed storage contract", true)
		return
	}
	if old == nil {
		add("storage", id, "added storage contract", false)
	} else {
		for _, key := range []string{"portId", "key", "scope", "consistency", "recordTypeId"} {
			if !reflect.DeepEqual(old[key], next[key]) {
				add("storage", id, "changed "+key, true)
			}
		}
		for _, key := range []string{"guarantees", "atomicWith"} {
			if !equalStringSet(old, next, key) {
				add("storage", id, "changed "+key, true)
			}
		}
	}
	compareShape := func(before, after Record, label string) {
		if ref := Text(before, "recordTypeId"); ref != "" && ref == Text(after, "recordTypeId") {
			storageShape(oldTypes, newTypes, ref, map[string]bool{}, func(change string, breaking bool) { add("storage", id, label+" "+change, breaking) })
		}
	}
	compareShape(old, next, "logical record")

	before := keyed(Rows(old, "implementations"), "providerId")
	after := keyed(Rows(next, "implementations"), "providerId")
	for provider, item := range before {
		following := after[provider]
		if following == nil {
			add("storage", id, "removed implementation "+provider, true)
			continue
		}
		compareShape(item, following, provider+" record")
		if !reflect.DeepEqual(item["schemaVersion"], following["schemaVersion"]) {
			add("storage", id, "changed "+provider+" schemaVersion", false)
		}
		for _, key := range []string{"engine", "object", "recordTypeId"} {
			if !reflect.DeepEqual(item[key], following[key]) {
				add("storage", id, "changed "+provider+" "+key, true)
			}
		}
		if !equalIndexSet(item["indexes"], following["indexes"]) {
			add("storage", id, "changed "+provider+" indexes", true)
		}
	}
	for provider, item := range after {
		if old != nil && before[provider] == nil {
			add("storage", id, "added implementation "+provider, false)
		}
		previous := keyed(Rows(before[provider], "migrations"), "id")
		following := keyed(Rows(item, "migrations"), "id")
		for migration, record := range following {
			if original := previous[migration]; original == nil && record["destructive"] == true {
				add("storage", id, "added destructive migration "+migration, true)
			} else if original != nil {
				if !reflect.DeepEqual(original["checksum"], record["checksum"]) {
					add("storage", id, "changed migration checksum "+migration, true)
				}
				if original["destructive"] != true && record["destructive"] == true {
					add("storage", id, "migration became destructive "+migration, true)
				}
				dependenciesBefore, dependenciesAfter := stringList(original, "dependsOn"), stringList(record, "dependsOn")
				slices.Sort(dependenciesBefore)
				slices.Sort(dependenciesAfter)
				if !slices.Equal(dependenciesBefore, dependenciesAfter) {
					add("storage", id, "changed migration dependencies "+migration, true)
				}
				if original["reversible"] == true && record["reversible"] != true {
					add("storage", id, "migration lost reversibility "+migration, true)
				}
			}
		}
		for migration := range previous {
			if following[migration] == nil {
				add("storage", id, "removed migration "+migration, true)
			}
		}
	}
}

func sameStoredProperty(old, next Record, key string) bool {
	switch key {
	case "nullable":
		return (old[key] == true) == (next[key] == true)
	case "constraints":
		narrows, widens := constraintChanges(old, next)
		return !narrows && !widens
	case "values":
		return equalScalarSet(old[key], next[key])
	case "memberTypeIds":
		if unorderedStoredMembers(old, next) {
			return equalScalarSet(old[key], next[key])
		}
		return reflect.DeepEqual(old[key], next[key])
	default:
		return reflect.DeepEqual(old[key], next[key])
	}
}

func unorderedStoredMembers(old, next Record) bool {
	kind := Text(old, "kind")
	return kind == Text(next, "kind") && slices.Contains([]string{"union", "intersection", "discriminatedUnion"}, kind)
}

// storageShape compares persistent definitions without the direction-dependent
// wire rules. Match record fields by name and follow each shared type once.
func storageShape(before, after map[string]Record, id string, seen map[string]bool, report func(string, bool)) {
	if id == "" || seen[id] {
		return
	}
	seen[id] = true
	old, next := before[id], after[id]
	if old == nil || next == nil {
		if old != nil || next != nil {
			report("changed availability of "+id, old != nil)
		}
		return
	}
	for _, key := range []string{"kind", "space", "representation", "format", "nullable", "constraints", "values", "discriminator",
		"baseTypeId", "keyTypeId", "elementTypeId", "successTypeId", "errorTypeId", "argumentTypeIds", "memberTypeIds"} {
		if !sameStoredProperty(old, next, key) {
			report("changed "+id+" "+key, true)
		}
	}
	follow := func(key string) {
		if ref := Text(old, key); ref == Text(next, key) {
			storageShape(before, after, ref, seen, report)
		}
	}
	for _, key := range []string{"baseTypeId", "keyTypeId", "elementTypeId", "successTypeId", "errorTypeId"} {
		follow(key)
	}
	for _, key := range []string{"argumentTypeIds", "memberTypeIds"} {
		previous, _ := old[key].([]any)
		following, _ := next[key].([]any)
		unordered := key == "memberTypeIds" && unorderedStoredMembers(old, next)
		members := map[string]bool{}
		if unordered {
			for _, value := range following {
				if ref, ok := value.(string); ok {
					members[ref] = true
				}
			}
		}
		for i, value := range previous {
			ref, ok := value.(string)
			if !ok {
				continue
			}
			if unordered && members[ref] || !unordered && i < len(following) && ref == following[i] {
				storageShape(before, after, ref, seen, report)
			}
		}
	}
	oldFields, newFields := keyed(Rows(old, "fields"), "name"), keyed(Rows(next, "fields"), "name")
	for _, name := range slices.Sorted(maps.Keys(oldFields)) {
		oldField, newField := oldFields[name], newFields[name]
		if newField == nil {
			report("removed "+id+"."+name, true)
			continue
		}
		for _, key := range []string{"typeId", "optional", "nullable", "constraints"} {
			if !sameStoredProperty(oldField, newField, key) {
				report("changed "+id+"."+name+" "+key, true)
			}
		}
		if ref := Text(oldField, "typeId"); ref == Text(newField, "typeId") {
			storageShape(before, after, ref, seen, report)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(newFields)) {
		field := newFields[name]
		if oldFields[name] == nil {
			report("added "+id+"."+name, field["optional"] != true && field["nullable"] != true)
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
