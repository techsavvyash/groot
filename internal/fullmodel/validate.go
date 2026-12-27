package fullmodel

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/runtimes/go/config"
)

// Validate rejects malformed IR, duplicate declarations, unresolved references
// and inconsistent typed graph facts.
func Validate(model map[string]any) error {
	_, err := NormalizeAndValidate(model)
	return err
}

// NormalizeAndValidate returns the very model checked by the schema and
// semantic validator, ready for graph and compatibility queries.
func NormalizeAndValidate(model map[string]any) (map[string]any, error) {
	normalized, err := normalize(model)
	if errors.Is(err, irjson.ErrLossyNumber) {
		return nil, err
	}
	if err != nil {
		return nil, errors.New("invalid JSON for IR 2.0")
	}
	if err := validate(normalized); err != nil {
		return nil, err
	}
	return normalized, nil
}

func validate(model row) error {
	resolved, err := resolveSchema()
	if err != nil {
		return err
	}
	if err := resolved.Validate(model); err != nil {
		return errors.New("document does not conform to the IR 2.0 schema")
	}
	ids := map[string]row{}
	keys := map[string]row{}
	for _, section := range sections {
		if section == "diagnostics" || section == "bindings" {
			continue
		}
		for _, fields := range rows(model, section) {
			if section == "configuration" {
				key := text(fields, "key")
				if keys[key] != nil {
					return fmt.Errorf("duplicate configuration key %s", key)
				}
				keys[key] = fields
				continue
			}
			id := text(fields, "id")
			if ids[id] != nil {
				return fmt.Errorf("duplicate model identifier %s", id)
			}
			ids[id] = fields
		}
	}
	for _, requirement := range rows(model, "requirements") {
		consumer := text(requirement, "consumerId")
		prefix, _, _ := strings.Cut(consumer, ":")
		if !slices.Contains([]string{"provider", "family", "operation", "route", "tool"}, prefix) {
			return fmt.Errorf("%s has invalid requirement consumer %s", text(requirement, "id"), consumer)
		}
	}
	for _, storage := range rows(model, "storage") {
		for _, target := range stringsField(storage, "atomicWith") {
			prefix, _, _ := strings.Cut(target, ":")
			if target == text(storage, "id") || !slices.Contains([]string{"storage", "operation", "event"}, prefix) || ids[target] == nil {
				return fmt.Errorf("%s has invalid atomicWith reference %s", text(storage, "id"), target)
			}
		}
	}
	for _, port := range rows(model, "ports") {
		seenMethods := map[string]bool{}
		for _, method := range rows(port, "methods") {
			errorIDs := stringsField(method, "errorIds")
			slices.Sort(errorIDs)
			key, err := json.Marshal(struct {
				Name                    string
				Inputs, Outputs, Errors []string
			}{text(method, "name"), stringsField(method, "inputs"), stringsField(method, "outputs"), errorIDs})
			if err != nil {
				return errors.New("invalid method signature")
			}
			if seenMethods[string(key)] {
				return fmt.Errorf("%s has duplicate method signature %s", text(port, "id"), text(method, "name"))
			}
			seenMethods[string(key)] = true
		}
	}
	rawConfig, err := json.Marshal(model["configuration"])
	if err != nil {
		return errors.New("invalid IR configuration declarations")
	}
	var definitions []config.Definition
	if err := json.Unmarshal(rawConfig, &definitions); err != nil {
		return errors.New("invalid IR configuration declarations")
	}
	if err := config.ValidateDefinitions(definitions); err != nil {
		return err
	}
	refs := references{ids: ids, config: keys, name: text(model, "name")}
	for _, section := range sections {
		if section == "diagnostics" {
			continue
		}
		for _, fields := range rows(model, section) {
			if err := refs.check(fields); err != nil {
				label := text(fields, "id")
				if label == "" {
					label = section
				}
				return fmt.Errorf("%s: %w", label, err)
			}
		}
	}
	if err := validateTypes(model); err != nil {
		return err
	}
	if err := validateTransports(model, ids); err != nil {
		return err
	}
	if err := validateBindings(model, ids); err != nil {
		return err
	}
	if err := validateTelemetry(model); err != nil {
		return err
	}
	modules := map[string][]string{}
	for _, module := range rows(model, "modules") {
		id := text(module, "id")
		modules[id] = stringsField(module, "imports")
		for _, port := range stringsField(module, "exports") {
			if text(ids[port], "moduleId") != id {
				return fmt.Errorf("%s exports foreign port %s", id, port)
			}
		}
	}
	if err := detectCycle(modules); err != nil {
		return fmt.Errorf("module imports: %w", err)
	}
	aliases := map[string][]string{}
	for _, definition := range rows(model, "types") {
		if slices.Contains([]string{"alias", "reference"}, text(definition, "kind")) {
			aliases[text(definition, "id")] = []string{text(definition, "baseTypeId")}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(aliases)) {
		targets := aliases[id]
		if targets[0] == "" {
			return fmt.Errorf("%s requires a base type", id)
		}
	}
	if err := detectCycle(aliases); err != nil {
		return fmt.Errorf("type aliases or references: %w", err)
	}
	for _, family := range rows(model, "families") {
		if err := validateFamily(family, keys, ids); err != nil {
			return err
		}
	}
	for _, workflow := range rows(model, "workflows") {
		if err := validateWorkflow(workflow); err != nil {
			return fmt.Errorf("%s: %w", text(workflow, "id"), err)
		}
	}
	return nil
}

func rows(fields row, key string) []row {
	entries, _ := fields[key].([]any)
	out := make([]row, 0, len(entries))
	for _, entry := range entries {
		if item, ok := entry.(row); ok {
			out = append(out, item)
		}
	}
	return out
}

func stringsField(fields row, key string) []string {
	entries, _ := fields[key].([]any)
	out := make([]string, 0, len(entries))
	for _, item := range entries {
		if value, ok := item.(string); ok {
			out = append(out, value)
		}
	}
	return out
}

type references struct {
	ids    map[string]row
	config map[string]row
	name   string
}

var singleReferences = []string{
	"moduleId", "consumerId", "portId", "requirementId", "targetId",
	"providerId", "successTypeId", "errorTypeId", "baseTypeId", "keyTypeId", "elementTypeId", "typeId",
	"inputTypeId", "outputTypeId", "operationId", "hostId", "payloadTypeId",
	"producerId", "recordTypeId", "fromId", "toId",
}

var listReferences = []string{
	"imports", "exports", "inputs", "outputs", "errorIds", "portIds",
	"memberTypeIds", "argumentTypeIds", "operationIds", "consumerIds", "consumers",
}

func (refs references) check(fields row) error {
	for _, key := range singleReferences {
		if key == "toId" && text(fields, "toService") != refs.name {
			continue
		}
		if id := text(fields, key); id != "" && refs.ids[id] == nil {
			return fmt.Errorf("unknown %s %s", key, id)
		}
	}
	for _, key := range listReferences {
		for _, id := range stringsField(fields, key) {
			if refs.ids[id] == nil {
				return fmt.Errorf("unknown %s reference %s", key, id)
			}
		}
	}
	configKeys := stringsField(fields, "configKeys")
	if selector := text(fields, "selectorKey"); selector != "" {
		configKeys = append(configKeys, selector)
	}
	if text(fields, "kind") == "config" {
		configKeys = append(configKeys, text(fields, "key"))
	}
	for _, key := range configKeys {
		if refs.config[key] == nil {
			return fmt.Errorf("unknown configuration key %s", key)
		}
		if text(fields, "kind") == "config" {
			if refs.config[key]["sensitive"] == true {
				return fmt.Errorf("configuration expression uses sensitive key %s", key)
			}
			if text(refs.config[key], "lifecycle") != "startup" {
				return fmt.Errorf("configuration expression requires a startup key: %s", key)
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		switch child := fields[key].(type) {
		case row:
			if err := refs.check(child); err != nil {
				return err
			}
		case []any:
			for _, item := range child {
				if object, ok := item.(row); ok {
					if err := refs.check(object); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func validateTransports(model row, ids map[string]row) error {
	type signature struct{ host, method, value string }
	seen := map[signature]string{}
	for _, section := range []string{"routes", "tools"} {
		transport, key := "http", "path"
		if section == "tools" {
			transport, key = "mcp", "name"
		}
		for _, item := range rows(model, section) {
			id, host := text(item, "id"), text(item, "hostId")
			if text(ids[host], "transport") != transport {
				return fmt.Errorf("%s requires a %s host", id, transport)
			}
			expression, _ := item[key].(row)
			value, literal := literalExpression(expression)
			if !literal {
				continue
			}
			identity := signature{host, text(item, "method"), value}
			if previous := seen[identity]; previous != "" {
				return fmt.Errorf("duplicate %s registrations %s and %s", transport, previous, id)
			}
			seen[identity] = id
		}
	}
	return nil
}

func literalExpression(expression row) (string, bool) {
	switch text(expression, "kind") {
	case "literal":
		value, ok := expression["value"].(string)
		return value, ok
	case "concat":
		var value strings.Builder
		for _, part := range rows(expression, "parts") {
			literal, ok := literalExpression(part)
			if !ok {
				return "", false
			}
			value.WriteString(literal)
		}
		return value.String(), true
	default:
		return "", false
	}
}

func validateBindings(model row, ids map[string]row) error {
	edges := map[string][]string{}
	bound := map[string]bool{}
	for _, binding := range rows(model, "bindings") {
		requirement := text(binding, "requirementId")
		target := text(binding, "targetId")
		consumer := text(ids[requirement], "consumerId")
		port := text(ids[requirement], "portId")
		if bound[requirement] {
			return fmt.Errorf("ambiguous binding for %s", requirement)
		}
		if !slices.Contains(stringsField(ids[target], "portIds"), port) {
			return fmt.Errorf("%s does not expose %s required by %s", target, port, requirement)
		}
		bound[requirement] = true
		edges[consumer] = append(edges[consumer], target)
	}
	if !slices.Contains(stringsField(model, "incomplete"), "bindings") {
		diagnostics := rows(model, "diagnostics")
		for _, requirement := range rows(model, "requirements") {
			id := text(requirement, "id")
			if !bound[id] && !bindingError(diagnostics, requirement) {
				return fmt.Errorf("missing binding for %s", id)
			}
		}
	}
	for _, family := range rows(model, "families") {
		id := text(family, "id")
		for _, candidate := range rows(family, "candidates") {
			edges[id] = append(edges[id], text(candidate, "providerId"))
		}
	}
	if err := detectCycle(edges); err != nil {
		return fmt.Errorf("provider graph: %w", err)
	}
	return nil
}

// A backend can explain an unresolved binding on the requirement itself,
// its ambiguous port, or a consumer with a diagnostic chain naming the port.
// An unrelated error must not mask missing bindings elsewhere in the graph.
func bindingError(diagnostics []row, requirement row) bool {
	id, port := text(requirement, "id"), text(requirement, "portId")
	for _, d := range diagnostics {
		if text(d, "severity") != "error" {
			continue
		}
		entity := text(d, "entityId")
		if entity == id || entity == port || entity == text(requirement, "consumerId") && slices.Contains(stringsField(d, "chain"), port) {
			return true
		}
	}
	return false
}

func validateFamily(family row, config, ids map[string]row) error {
	id := text(family, "id")
	selector := config[text(family, "selectorKey")]
	if text(selector, "type") != "provider" || text(selector, "lifecycle") != "startup" {
		return fmt.Errorf("%s requires a startup provider selector", id)
	}
	allowed := stringsField(selector, "values")
	seen := map[string]bool{}
	for _, candidate := range rows(family, "candidates") {
		name := text(candidate, "name")
		provider := text(candidate, "providerId")
		if seen[name] || !slices.Contains(allowed, name) {
			return fmt.Errorf("%s has invalid or duplicate candidate %s", id, name)
		}
		seen[name] = true
		portIDs := stringsField(ids[provider], "portIds")
		for _, port := range stringsField(family, "portIds") {
			if !slices.Contains(portIDs, port) {
				return fmt.Errorf("%s candidate %s is missing %s", id, name, port)
			}
		}
	}
	if len(seen) != len(allowed) {
		return fmt.Errorf("%s candidates differ from selector values", id)
	}
	return nil
}

func detectCycle(graph map[string][]string) error {
	state := map[string]uint8{}
	var path []string
	var visit func(string) error
	visit = func(id string) error {
		switch state[id] {
		case 1:
			start := slices.Index(path, id)
			return fmt.Errorf("cycle %s", strings.Join(append(path[start:], id), " -> "))
		case 2:
			return nil
		}
		state[id] = 1
		path = append(path, id)
		for _, child := range graph[id] {
			if err := visit(child); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[id] = 2
		return nil
	}
	for _, id := range slices.Sorted(maps.Keys(graph)) {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}

func validateWorkflow(workflow row) error {
	steps := map[string]row{}
	incoming := map[string][]workflowEdge{}
	outgoing := map[string][]string{}
	transactions := map[string]bool{}
	complete := workflow["complete"] == true
	if complete && text(workflow, "evidence") == "inferred" {
		return errors.New("inferred workflows cannot claim completeness")
	}
	for _, step := range rows(workflow, "steps") {
		id := text(step, "id")
		if steps[id] != nil {
			return fmt.Errorf("duplicate workflow step %s", id)
		}
		steps[id] = step
		if target := text(step, "targetId"); target != "" {
			prefix, _, _ := strings.Cut(target, ":")
			var allowed []string
			switch text(step, "kind") {
			case "read", "write":
				allowed = []string{"storage", "port", "provider", "family", "operation"}
			case "publish", "consume", "enqueue":
				allowed = []string{"event", "link", "port"}
			case "invoke", "compensate":
				allowed = []string{"operation", "port", "provider", "family", "link"}
			}
			if len(allowed) != 0 && !slices.Contains(allowed, prefix) {
				return fmt.Errorf("%s: %s is not a valid %s target", id, target, text(step, "kind"))
			}
		}
		if transaction := text(step, "transaction"); transaction != "" {
			transactions[transaction] = true
		} else if complete && slices.Contains([]string{"begin", "commit", "rollback"}, text(step, "kind")) {
			return fmt.Errorf("%s requires a transaction tag", id)
		}
	}
	for _, stepID := range slices.Sorted(maps.Keys(steps)) {
		step := steps[stepID]
		if id := text(step, "compensateWith"); id != "" && steps[id] == nil {
			return fmt.Errorf("unknown compensation step %s", id)
		}
	}
	for _, edge := range rows(workflow, "edges") {
		from, to := text(edge, "from"), text(edge, "to")
		if steps[from] == nil || steps[to] == nil {
			return fmt.Errorf("unknown workflow edge %s -> %s", from, to)
		}
		outgoing[from] = append(outgoing[from], to)
		incoming[to] = append(incoming[to], workflowEdge{from, text(edge, "on")})
	}
	if err := detectCycle(outgoing); err != nil {
		return err
	}
	for _, transaction := range slices.Sorted(maps.Keys(transactions)) {
		if err := validateTransaction(transaction, steps, incoming, outgoing, complete); err != nil {
			return err
		}
	}
	return nil
}

type workflowEdge struct{ from, event string }

func validateTransaction(transaction string, steps map[string]row, incoming map[string][]workflowEdge, outgoing map[string][]string, complete bool) error {
	const (
		initial = 1 << iota
		active
		committed
		rolledBack
	)
	states := map[string]int{}
	inputs := map[string]int{}
	var stateAt func(string) (int, error)
	stateAt = func(id string) (int, error) {
		if state := states[id]; state != 0 {
			return state, nil
		}
		state := 0
		for _, predecessor := range incoming[id] {
			previous, err := stateAt(predecessor.from)
			if err != nil {
				return 0, err
			}
			if predecessor.event == "failure" || predecessor.event == "timeout" {
				previous = inputs[predecessor.from]
			}
			state |= previous
		}
		if state == 0 {
			state = initial
		}
		inputs[id] = state
		step := steps[id]
		tag := text(step, "transaction")
		switch text(step, "kind") {
		case "read", "write", "enqueue":
			if complete && tag == transaction && state != active {
				return 0, fmt.Errorf("%s requires active transaction %s on every incoming path", id, transaction)
			}
		case "publish":
			if state&active != 0 || tag == transaction && state != committed || tag == "" && state&rolledBack != 0 {
				return 0, fmt.Errorf("%s publishes before transaction %s commits", id, transaction)
			}
		case "begin", "commit", "rollback":
			if tag == transaction {
				switch text(step, "kind") {
				case "begin":
					if state&active != 0 {
						return 0, errors.New("transaction begins while active")
					}
					state = active
				case "commit":
					if state != active {
						return 0, errors.New("transaction commits before beginning")
					}
					state = committed
				case "rollback":
					if state != active {
						return 0, errors.New("transaction rolls back before beginning")
					}
					state = rolledBack
				}
			}
		}
		states[id] = state
		return state, nil
	}
	for _, id := range slices.Sorted(maps.Keys(steps)) {
		state, err := stateAt(id)
		if err != nil {
			return err
		}
		if complete && (len(outgoing[id]) == 0 || text(steps[id], "kind") == "end") && state&active != 0 {
			return fmt.Errorf("%s terminates with transaction %s still open", id, transaction)
		}
	}
	return nil
}
