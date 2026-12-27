package modelquery

import (
	"maps"
	"reflect"
	"slices"
)

type architectureReporter func(section, id, change string, breaking bool)

func compareArchitecture(add func(section, id, change string, breaking bool), before, after Index) {
	old, next := architectureRows(before), architectureRows(after)
	aliases := generatedProviderAliases(old["providers"], next["providers"])
	oldExports, nextExports := exportedPorts(old), exportedPorts(next)
	sectionNames := []struct{ key, label string }{
		{"modules", "module"}, {"ports", "port"}, {"providers", "provider"}, {"families", "provider family"},
	}
	for _, section := range sectionNames {
		diffArchitectureRows(add, section.key, section.label, old[section.key], next[section.key], aliases, oldExports, nextExports, before, after)
	}
	compareArchitectureRequirements(add, old["requirements"], next["requirements"], before, after, aliases)
	compareWorkflowBehavior(add, old["workflows"], next["workflows"], aliases)
}

func architectureRows(index Index) map[string]map[string]Record {
	result := make(map[string]map[string]Record)
	for _, node := range index.Graph.Nodes {
		switch node.Section {
		case "modules", "ports", "providers", "families", "requirements", "workflows":
		default:
			continue
		}
		if result[node.Section] == nil {
			result[node.Section] = make(map[string]Record)
		}
		result[node.Section][node.ID] = index.Items[node.ID]
	}
	return result
}

func exportedPorts(rows map[string]map[string]Record) map[string]bool {
	result := make(map[string]bool)
	for _, module := range rows["modules"] {
		for _, port := range stringList(module, "exports") {
			result[port] = true
		}
	}
	for id, port := range rows["ports"] {
		if Text(port, "visibility") == "exported" {
			result[id] = true
		}
	}
	return result
}

func diffArchitectureRows(add architectureReporter, section, label string, old, next map[string]Record, aliases map[string]string, oldExports, nextExports map[string]bool, before, after Index) {
	matched := make(map[string]bool)
	for _, id := range slices.Sorted(maps.Keys(old)) {
		following := id
		if replacement := aliases[id]; section == "providers" && replacement != "" {
			following = replacement
		}
		prior, current := old[id], next[following]
		if current == nil {
			add("architecture", id, "removed "+label, section == "ports" && oldExports[id])
			continue
		}
		matched[following] = true
		field := func(key, label string, breaking bool) {
			if !reflect.DeepEqual(prior[key], current[key]) {
				add("architecture", following, "changed "+label, breaking)
			}
		}
		set := func(key, label string) {
			if !equalStringSet(prior, current, key) {
				add("architecture", following, "changed "+label, false)
			}
		}
		switch section {
		case "modules":
			set("imports", "module imports")
			// Port visibility changes are reported on the affected port.
			for _, port := range stringList(prior, "exports") {
				if !slices.Contains(stringList(current, "exports"), port) && nextExports[port] {
					add("architecture", id, "removed module export "+port, true)
				}
			}
			for _, port := range stringList(current, "exports") {
				if !slices.Contains(stringList(prior, "exports"), port) && oldExports[port] {
					add("architecture", id, "added module export "+port, false)
				}
			}
		case "ports":
			field("moduleId", "port owner", oldExports[id])
			field("direction", "port direction", oldExports[id])
			if oldExports[id] != nextExports[id] {
				change := "exported port"
				if oldExports[id] {
					change = "withdrew exported port"
				}
				add("architecture", id, change, oldExports[id])
			}
			comparePortMethods(add, id, prior, current, before, after, oldExports[id])
		case "providers":
			if following == id {
				field("constructor", "provider constructor", false)
			}
			field("moduleId", "provider owner", false)
			field("kind", "provider kind", false)
			field("scope", "provider lifecycle scope", false)
			if (prior["cleanup"] == true) != (current["cleanup"] == true) {
				add("architecture", following, "changed provider cleanup", false)
			}
			set("configKeys", "provider configuration keys")
			set("portIds", "provided ports")
		case "families":
			field("moduleId", "provider family owner", false)
			field("selectorKey", "provider family selector", false)
			set("portIds", "provider family ports")
			compareFamilyCandidates(add, id, prior, current, aliases)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(next)) {
		if !matched[id] {
			add("architecture", id, "added "+label, false)
		}
	}
}

func generatedRecord(old, next Record) bool {
	return Text(old, "evidence") == "generated" || Text(next, "evidence") == "generated"
}

// A unique generated provider with the same graph role can move without
// changing its bindings. Never infer equivalence for ambiguous candidates.
func generatedProviderAliases(old, next map[string]Record) map[string]string {
	result := make(map[string]string)
	reverse := make(map[string]int)
	for id, prior := range old {
		if next[id] != nil {
			continue
		}
		var candidates []string
		for target, current := range next {
			if old[target] == nil && generatedRecord(prior, current) &&
				Text(prior, "kind") != "candidate" &&
				Text(prior, "moduleId") == Text(current, "moduleId") &&
				Text(prior, "kind") == Text(current, "kind") &&
				Text(prior, "scope") == Text(current, "scope") &&
				equalStringSet(prior, current, "portIds") {
				candidates = append(candidates, target)
				reverse[target]++
			}
		}
		if len(candidates) == 1 {
			result[id] = candidates[0]
		}
	}
	for id, target := range result {
		if reverse[target] != 1 {
			delete(result, id)
		}
	}
	return result
}

func architectureTarget(id string, aliases map[string]string) string {
	if replacement := aliases[id]; replacement != "" {
		return replacement
	}
	return id
}

func compareFamilyCandidates(add architectureReporter, id string, old, next Record, aliases map[string]string) {
	prior, current := keyed(Rows(old, "candidates"), "name"), keyed(Rows(next, "candidates"), "name")
	for _, name := range slices.Sorted(maps.Keys(prior)) {
		switch {
		case current[name] == nil:
			add("architecture", id, "removed provider candidate "+name, false)
		case architectureTarget(Text(prior[name], "providerId"), aliases) != Text(current[name], "providerId"):
			add("architecture", id, "rebound provider candidate "+name, false)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(current)) {
		if prior[name] == nil {
			add("architecture", id, "added provider candidate "+name, false)
		}
	}
}

func comparePortMethods(add architectureReporter, id string, old, next Record, before, after Index, exported bool) {
	if old["methods"] == nil || next["methods"] == nil {
		return
	}
	methods := func(port Record) map[string][]Record {
		result := make(map[string][]Record)
		for _, method := range Rows(port, "methods") {
			name := Text(method, "name")
			result[name] = append(result[name], method)
		}
		return result
	}
	prior, current := methods(old), methods(next)
	for _, name := range slices.Sorted(maps.Keys(prior)) {
		switch {
		case len(current[name]) == 0:
			add("architecture", id, "removed port method "+name, exported)
		case !samePortMethods(prior[name], current[name], before, after):
			add("architecture", id, "changed signature of port method "+name, exported)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(current)) {
		if len(prior[name]) == 0 {
			add("architecture", id, "added port method "+name, exported)
		}
	}
}

func samePortMethods(prior, current []Record, before, after Index) bool {
	if len(prior) != len(current) {
		return false
	}
	used := make([]bool, len(current))
	for _, method := range prior {
		found := -1
		for i, candidate := range current {
			if !used[i] && equalStringSet(method, candidate, "errorIds") &&
				samePortTypes(method, candidate, "inputs", before, after) &&
				samePortTypes(method, candidate, "outputs", before, after) {
				found = i
				break
			}
		}
		if found < 0 {
			return false
		}
		used[found] = true
	}
	return true
}

func samePortTypes(old, next Record, field string, before, after Index) bool {
	a, b := stringList(old, field), stringList(next, field)
	if len(a) != len(b) {
		return false
	}
	for i, id := range a {
		if before.Items[id] == nil || after.Items[b[i]] == nil {
			if id != b[i] {
				return false
			}
			continue
		}
		same := true
		context := wireComparison{
			before: before.Items, after: after.Items, seen: map[typePair]bool{},
			report: func(string, bool) { same = false },
		}
		context.compare(id, b[i], field)
		if !same {
			return false
		}
	}
	return true
}

type requirementIdentity struct{ consumer, port string }

func compareArchitectureRequirements(add architectureReporter, old, next map[string]Record, before, after Index, aliases map[string]string) {
	identity := func(record Record, aliases map[string]string) requirementIdentity {
		return requirementIdentity{architectureTarget(Text(record, "consumerId"), aliases), Text(record, "portId")}
	}
	current := make(map[requirementIdentity]string)
	for _, id := range slices.Sorted(maps.Keys(next)) {
		current[identity(next[id], nil)] = id
	}
	matched := make(map[requirementIdentity]bool)
	beforeBindings, afterBindings := architectureBindings(before), architectureBindings(after)
	for _, id := range slices.Sorted(maps.Keys(old)) {
		key := identity(old[id], aliases)
		following, exists := current[key]
		if !exists {
			add("architecture", id, "removed dependency on "+key.port, false)
			continue
		}
		matched[key] = true
		original := slices.Clone(beforeBindings[id])
		for i, target := range original {
			original[i] = architectureTarget(target, aliases)
		}
		slices.Sort(original)
		if !slices.Equal(original, afterBindings[following]) {
			add("architecture", following, "changed binding for "+key.port, false)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(next)) {
		key := identity(next[id], nil)
		if !matched[key] {
			add("architecture", id, "added dependency on "+key.port, false)
		}
	}
}

func architectureBindings(index Index) map[string][]string {
	result := make(map[string][]string)
	for _, edge := range index.Graph.Edges {
		if edge.Kind == "binding" {
			result[edge.From] = append(result[edge.From], edge.To)
		}
	}
	for _, targets := range result {
		slices.Sort(targets)
	}
	return result
}

func compareWorkflowBehavior(add architectureReporter, old, next map[string]Record, aliases map[string]string) {
	for _, id := range slices.Sorted(maps.Keys(old)) {
		prior, current := old[id], next[id]
		if current == nil {
			add("behavior", id, "removed workflow", false)
			continue
		}
		for _, field := range []struct{ key, label string }{
			{"moduleId", "owner"}, {"operationId", "operation"}, {"complete", "completeness"},
		} {
			if !reflect.DeepEqual(prior[field.key], current[field.key]) {
				add("behavior", id, "changed workflow "+field.label, false)
			}
		}
		beforeSteps, afterSteps := keyed(Rows(prior, "steps"), "id"), keyed(Rows(current, "steps"), "id")
		for _, step := range slices.Sorted(maps.Keys(beforeSteps)) {
			a, b := beforeSteps[step], afterSteps[step]
			if b == nil {
				add("behavior", id, "removed workflow step "+step, false)
				continue
			}
			for _, field := range []struct{ key, label string }{
				{"kind", "kind"}, {"transaction", "transaction"}, {"compensateWith", "compensation"},
			} {
				if !reflect.DeepEqual(a[field.key], b[field.key]) {
					add("behavior", id, "changed "+field.label+" of "+step, false)
				}
			}
			if architectureTarget(Text(a, "targetId"), aliases) != Text(b, "targetId") {
				add("behavior", id, "changed target of "+step, false)
			}
		}
		for _, step := range slices.Sorted(maps.Keys(afterSteps)) {
			if beforeSteps[step] == nil {
				add("behavior", id, "added workflow step "+step, false)
			}
		}
		compareWorkflowEdges(add, id, prior, current)
	}
	for _, id := range slices.Sorted(maps.Keys(next)) {
		if old[id] == nil {
			add("behavior", id, "added workflow", false)
		}
	}
}

func compareWorkflowEdges(add architectureReporter, id string, old, next Record) {
	edges := func(workflow Record) map[string][]string {
		result := make(map[string][]string)
		for _, edge := range Rows(workflow, "edges") {
			from, to, on := Text(edge, "from"), Text(edge, "to"), Text(edge, "on")
			label := from + " to " + to
			if on != "" {
				label += " on " + on
			}
			result[label] = append(result[label], Text(edge, "condition"))
		}
		for _, conditions := range result {
			slices.Sort(conditions)
		}
		return result
	}
	prior, current := edges(old), edges(next)
	for _, edge := range slices.Sorted(maps.Keys(prior)) {
		switch {
		case current[edge] == nil:
			add("behavior", id, "removed workflow edge "+edge, false)
		case !slices.Equal(prior[edge], current[edge]):
			add("behavior", id, "changed workflow edge condition "+edge, false)
		}
	}
	for _, edge := range slices.Sorted(maps.Keys(current)) {
		if prior[edge] == nil {
			add("behavior", id, "added workflow edge "+edge, false)
		}
	}
}
