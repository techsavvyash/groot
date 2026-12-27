// Package modelquery derives cross-references and compatibility results from IR 2.0.
package modelquery

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/scanner"
)

type Record = map[string]any

type Node struct {
	ID      string `json:"id"`
	Section string `json:"section"`
}

type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}

type Index struct {
	Graph Graph
	Items map[string]Record
}

func Text(record Record, key string) string {
	value, _ := record[key].(string)
	return value
}

func Rows(record Record, key string) []Record {
	list, _ := record[key].([]any)
	out := make([]Record, 0, len(list))
	for _, element := range list {
		if item, ok := element.(Record); ok {
			out = append(out, item)
		}
	}
	return out
}

func Build(model Record) Index {
	index := Index{Graph: Graph{Nodes: []Node{}, Edges: []Edge{}}, Items: map[string]Record{}}
	for _, section := range slices.Sorted(maps.Keys(model)) {
		for _, record := range Rows(model, section) {
			id := Text(record, "id")
			if section == "configuration" {
				id = "config:" + Text(record, "key")
			}
			if id != "" {
				index.Graph.Nodes = append(index.Graph.Nodes, Node{ID: id, Section: section})
				index.Items[id] = record
			}
		}
	}
	seen := map[Edge]bool{}
	add := func(edge Edge) {
		if edge.From != edge.To && index.Items[edge.From] != nil && index.Items[edge.To] != nil && !seen[edge] {
			index.Graph.Edges = append(index.Graph.Edges, edge)
			seen[edge] = true
		}
	}
	for _, node := range index.Graph.Nodes {
		addReferences(node.ID, index.Items[node.ID], add)
		if node.Section == "workflows" {
			for _, edge := range Rows(index.Items[node.ID], "edges") {
				if Text(edge, "on") == "condition" {
					addGuardReferences(node.ID, Text(edge, "condition"), add)
				}
			}
		}
	}
	for _, event := range Rows(model, "events") {
		for _, consumer := range stringList(event, "consumers") {
			add(Edge{From: consumer, To: Text(event, "id"), Kind: "consumes"})
		}
	}
	for _, binding := range Rows(model, "bindings") {
		requirement := Text(binding, "requirementId")
		target := Text(binding, "targetId")
		add(Edge{From: requirement, To: target, Kind: "binding"})
		add(Edge{From: Text(index.Items[requirement], "consumerId"), To: target, Kind: "dependsOn"})
	}
	slices.SortFunc(index.Graph.Nodes, func(a, b Node) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(index.Graph.Edges, func(a, b Edge) int {
		if a.From != b.From {
			return strings.Compare(a.From, b.From)
		}
		if a.To != b.To {
			return strings.Compare(a.To, b.To)
		}
		return strings.Compare(a.Kind, b.Kind)
	})
	return index
}

// IR 2.0 stores conditions as text. Recognize the compiler's config("key")
// notation, skipping quoted literals and never evaluating an expression.
func addGuardReferences(workflow, condition string, add func(Edge)) {
	var tokens scanner.Scanner
	tokens.Init(strings.NewReader(condition))
	tokens.Mode = scanner.ScanIdents | scanner.ScanStrings | scanner.ScanRawStrings | scanner.ScanChars
	tokens.Error = func(*scanner.Scanner, string) {} // Older conditions can be arbitrary prose.
	for token := tokens.Scan(); token != scanner.EOF; token = tokens.Scan() {
		if token != scanner.Ident || tokens.TokenText() != "config" || tokens.Scan() != '(' || tokens.Scan() != scanner.String {
			continue
		}
		key, err := strconv.Unquote(tokens.TokenText())
		if err == nil && tokens.Scan() == ')' {
			add(Edge{From: workflow, To: "config:" + key, Kind: "guard"})
		}
	}
}

var refFields = []string{"moduleId", "portId", "portIds", "imports", "exports", "providerId", "operationId", "operationIds", "hostId", "consumerId", "consumerIds", "producerId", "payloadTypeId", "inputTypeId", "outputTypeId", "baseTypeId", "successTypeId", "errorTypeId", "keyTypeId", "typeId", "elementTypeId", "memberTypeIds", "argumentTypeIds", "inputs", "outputs", "errorIds", "atomicWith", "targetId", "recordTypeId", "fromId"}

func addReferences(from string, record Record, add func(Edge)) {
	for _, key := range refFields {
		if key == "consumerId" || key == "fromId" {
			add(Edge{From: Text(record, key), To: from, Kind: key})
			continue
		}
		if value := Text(record, key); value != "" {
			add(Edge{From: from, To: value, Kind: key})
		}
		if list, ok := record[key].([]any); ok {
			for _, element := range list {
				if value, ok := element.(string); ok {
					add(Edge{From: from, To: value, Kind: key})
				}
			}
		}
	}
	for _, key := range []string{"selectorKey", "key"} {
		if value := Text(record, key); value != "" {
			add(Edge{From: from, To: "config:" + value, Kind: key})
		}
	}
	if list, ok := record["configKeys"].([]any); ok {
		for _, item := range list {
			if key, ok := item.(string); ok {
				add(Edge{From: from, To: "config:" + key, Kind: "configKeys"})
			}
		}
	}
	for _, value := range record {
		switch child := value.(type) {
		case Record:
			addReferences(from, child, add)
		case []any:
			for _, item := range child {
				if object, ok := item.(Record); ok {
					addReferences(from, object, add)
				}
			}
		}
	}
}

type Impact struct {
	ID         string   `json:"id"`
	Dependents []string `json:"dependents"`
}

func (index Index) Impact(id string) (Impact, error) {
	if index.Items[id] == nil {
		return Impact{ID: id, Dependents: []string{}}, fmt.Errorf("unknown identifier %s", id)
	}
	return downstreamImpact(id, index.Graph.Edges), nil
}

func downstreamImpact(id string, edges []Edge) Impact {
	result := Impact{ID: id, Dependents: []string{}}
	reverse := map[string][]string{}
	for _, edge := range edges {
		reverse[edge.To] = append(reverse[edge.To], edge.From)
	}
	seen := map[string]bool{id: true}
	queue := []string{id}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, item := range reverse[next] {
			if seen[item] {
				continue
			}
			seen[item] = true
			queue = append(queue, item)
			result.Dependents = append(result.Dependents, item)
		}
	}
	slices.Sort(result.Dependents)
	return result
}

type Context struct {
	ID    string            `json:"id"`
	Items map[string]Record `json:"items"`
	Graph Graph             `json:"graph"`
}

func (index Index) Context(id string) (Context, error) {
	result := Context{ID: id, Items: map[string]Record{}, Graph: Graph{Nodes: []Node{}, Edges: []Edge{}}}
	if item := index.Items[id]; item != nil {
		result.Items[id] = item
	} else {
		return result, fmt.Errorf("unknown identifier %s", id)
	}
	for _, edge := range index.Graph.Edges {
		if edge.From == id || edge.To == id {
			result.Graph.Edges = append(result.Graph.Edges, edge)
			result.Items[edge.From] = index.Items[edge.From]
			result.Items[edge.To] = index.Items[edge.To]
		}
	}
	for _, node := range index.Graph.Nodes {
		if result.Items[node.ID] != nil {
			result.Graph.Nodes = append(result.Graph.Nodes, node)
		}
	}
	return result, nil
}

func Mermaid(graph Graph) string {
	var output strings.Builder
	output.WriteString("flowchart LR\n")
	labels := map[string]string{}
	for i, node := range graph.Nodes {
		label := fmt.Sprintf("n%d", i)
		labels[node.ID] = label
		fmt.Fprintf(&output, "  %s[%q]\n", label, node.ID)
	}
	for _, edge := range graph.Edges {
		fmt.Fprintf(&output, "  %s -->|%s| %s\n", labels[edge.From], edge.Kind, labels[edge.To])
	}
	return output.String()
}

// ResolveAny allows a fully qualified ID of any kind for generic queries.
// Short names retain the CLI's default operation lookup.
func (index Index) ResolveAny(name string) (string, error) {
	if index.Items[name] != nil {
		return name, nil
	}
	return index.Resolve("operation", name)
}

// Resolve accepts a semantic ID or a short name in the requested section.
func (index Index) Resolve(kind, name string) (string, error) {
	if index.Items[name] != nil {
		if !strings.HasPrefix(name, kind+":") {
			return "", fmt.Errorf("expected a %s identifier", kind)
		}
		return name, nil
	}
	if name == "" {
		return "", fmt.Errorf("missing %s identifier", kind)
	}
	if index.Items[kind+":"+name] != nil {
		return kind + ":" + name, nil
	}
	wanted := normalizeName(name)
	var match string
	for _, node := range index.Graph.Nodes {
		prefix, tail, ok := strings.Cut(node.ID, ":")
		if !ok || prefix != kind {
			continue
		}
		if prefix == "port" {
			parts := strings.Split(tail, "/")
			if len(parts) == 3 {
				tail = parts[0] + "/" + parts[2]
			}
		}
		constructorMatch := false
		if kind == "provider" {
			constructor := Text(index.Items[node.ID], "constructor")
			constructorMatch = constructor == name || strings.HasSuffix(constructor, "/"+name)
		}
		if !constructorMatch && normalizeName(tail) != wanted {
			continue
		}
		if match != "" {
			return "", fmt.Errorf("ambiguous identifier %s", name)
		}
		match = node.ID
	}
	if match == "" {
		return "", fmt.Errorf("unknown identifier %s", name)
	}
	return match, nil
}

func normalizeName(name string) string {
	return strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(name))
}

func WorkflowGraph(workflow Record) Graph {
	graph := Graph{Nodes: []Node{}, Edges: []Edge{}}
	for _, step := range Rows(workflow, "steps") {
		graph.Nodes = append(graph.Nodes, Node{ID: Text(step, "id"), Section: Text(step, "kind")})
	}
	for _, edge := range Rows(workflow, "edges") {
		graph.Edges = append(graph.Edges, Edge{From: Text(edge, "from"), To: Text(edge, "to"), Kind: Text(edge, "on")})
	}
	return graph
}

func SelectStorage(model Record, name string) (string, error) {
	index := Build(model)
	id, err := index.Resolve("storage", name)
	if err != nil {
		port, portErr := index.Resolve("port", name)
		if portErr != nil {
			return "", err
		}
		for _, record := range Rows(model, "storage") {
			if Text(record, "portId") == port {
				if id != "" {
					return "", fmt.Errorf("ambiguous storage for %s", port)
				}
				id = Text(record, "id")
			}
		}
		if id == "" {
			return "", err
		}
	}
	return id, nil
}
