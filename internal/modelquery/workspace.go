package modelquery

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"gopkg.in/yaml.v3"
)

type Service struct {
	Path  string `json:"path"`
	Model Record `json:"model"`
}

type Workspace struct {
	Version  int       `json:"version"`
	Services []Service `json:"services"`
}

// ValidServicePath reports whether a service path is local, clean and
// slash-separated as required by the workspace contract. "." names the root.
func ValidServicePath(path string) bool {
	if !fs.ValidPath(path) || !filepath.IsLocal(path) || strings.ContainsAny(path, "\\\x00") {
		return false
	}
	return !(len(path) >= 2 && path[1] == ':' &&
		(path[0] >= 'a' && path[0] <= 'z' || path[0] >= 'A' && path[0] <= 'Z'))
}

func ReadWorkspace(dir string, inspect func(string) (Record, error)) (Workspace, error) {
	var workspace Workspace
	root, err := os.OpenRoot(dir)
	if err != nil {
		return workspace, err
	}
	defer root.Close()
	file, err := filetree.Read(root, "groot.work.yaml")
	if err != nil {
		return workspace, err
	}
	if !file.Exists() {
		return workspace, errors.New("groot.work.yaml is required")
	}
	var declaration struct {
		Version  int      `yaml:"version"`
		Services []string `yaml:"services"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(file.Data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&declaration); err != nil || declaration.Version != 1 || len(declaration.Services) == 0 {
		return workspace, errors.New("groot.work.yaml requires version 1 and nonempty services")
	}
	if err := decoder.Decode(&yaml.Node{}); err != io.EOF {
		return workspace, errors.New("groot.work.yaml requires one document")
	}
	paths := map[string]bool{}
	names := map[string]bool{}
	workspace.Version = 1
	for _, path := range declaration.Services {
		if !ValidServicePath(path) || paths[path] {
			return workspace, errors.New("workspace contains an invalid or duplicate service path")
		}
		paths[path] = true
		if err := filetree.CheckDirectory(root, path); err != nil {
			return workspace, err
		}
		sub, err := root.OpenRoot(path)
		if err != nil {
			return workspace, err
		}
		sub.Close()
		model, err := inspect(filepath.Join(dir, path))
		if err != nil {
			return workspace, fmt.Errorf("inspect workspace service %s: %w", path, err)
		}
		name := Text(model, "name")
		if names[name] {
			return workspace, fmt.Errorf("duplicate workspace service %s", name)
		}
		names[name] = true
		workspace.Services = append(workspace.Services, Service{Path: path, Model: model})
	}
	slices.SortFunc(workspace.Services, func(a, b Service) int { return strings.Compare(Text(a.Model, "name"), Text(b.Model, "name")) })
	return workspace, nil
}

func (workspace Workspace) Dependencies() (Graph, error) {
	graph := Graph{Nodes: []Node{}, Edges: []Edge{}}
	indexes := map[string]Index{}
	for _, service := range workspace.Services {
		name := Text(service.Model, "name")
		indexes[name] = Build(service.Model)
		local := indexes[name].Graph
		for _, node := range local.Nodes {
			graph.Nodes = append(graph.Nodes, Node{ID: name + "/" + node.ID, Section: node.Section})
		}
		for _, edge := range local.Edges {
			graph.Edges = append(graph.Edges, Edge{From: name + "/" + edge.From, To: name + "/" + edge.To, Kind: edge.Kind})
		}
	}
	models := map[string]Record{}
	for _, service := range workspace.Services {
		models[Text(service.Model, "name")] = service.Model
	}
	var problems []error
	for _, name := range slices.Sorted(maps.Keys(models)) {
		for _, link := range orderedWorkspaceRows(models[name], "links") {
			to := Text(link, "toService")
			target := Text(link, "toId")
			if indexes[to].Items[target] == nil {
				problems = append(problems, fmt.Errorf("%s links to unknown workspace target %s/%s", Text(link, "id"), to, target))
				continue
			}
			registrations, err := workspaceLinkRegistrations(link, models[to], indexes[to])
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", Text(link, "id"), err))
				continue
			}
			from, transport := name+"/"+Text(link, "id"), Text(link, "transport")
			graph.Edges = append(graph.Edges, Edge{From: from, To: to + "/" + target, Kind: transport})
			for _, registration := range registrations {
				graph.Edges = append(graph.Edges, Edge{From: from, To: to + "/" + registration, Kind: transport})
			}
		}
	}
	slices.SortFunc(graph.Nodes, func(a, b Node) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(graph.Edges, func(a, b Edge) int {
		if from := strings.Compare(a.From, b.From); from != 0 {
			return from
		}
		if to := strings.Compare(a.To, b.To); to != 0 {
			return to
		}
		return strings.Compare(a.Kind, b.Kind)
	})
	return graph, errors.Join(problems...)
}

func orderedWorkspaceRows(model Record, section string) []Record {
	rows := Rows(model, section)
	slices.SortFunc(rows, func(a, b Record) int { return strings.Compare(Text(a, "id"), Text(b, "id")) })
	return rows
}

func workspaceLinkRegistrations(link, targetModel Record, index Index) ([]string, error) {
	target := Text(link, "toId")
	transport := Text(link, "transport")
	version := Text(link, "contractVersion")
	switch transport {
	case "http", "mcp":
		if !strings.HasPrefix(target, "operation:") {
			return nil, fmt.Errorf("%s link target must be an operation", transport)
		}
		section := "routes"
		if transport == "mcp" {
			section = "tools"
		}
		var matched []string
		for _, registration := range orderedWorkspaceRows(targetModel, section) {
			if !matchesWorkspaceRegistration(link, registration, index, transport) {
				continue
			}
			output := Text(registration, "outputTypeId")
			if output == "" {
				output = Text(index.Items[target], "outputTypeId")
			}
			if err := validateAcceptedOutput(link, index, output); err != nil {
				return nil, err
			}
			matched = append(matched, Text(registration, "id"))
		}
		if len(matched) > 0 {
			return matched, nil
		}
		if version != "" {
			return nil, fmt.Errorf("%s operation %s has no exposed contract matching version %s", transport, target, version)
		}
		return nil, fmt.Errorf("%s operation %s is not exposed", transport, target)
	case "queue", "event":
		queue := Text(link, "queue")
		var events []Record
		switch {
		case strings.HasPrefix(target, "event:"):
			events = []Record{index.Items[target]}
		case transport == "queue" && strings.HasPrefix(target, "operation:"):
			for _, event := range Rows(targetModel, "events") {
				if slices.Contains(stringList(event, "consumers"), target) {
					events = append(events, event)
				}
			}
		default:
			return nil, fmt.Errorf("%s link requires an event or queue operation target", transport)
		}
		var matched []Record
		for _, event := range events {
			channel := Text(event, "channel")
			if transport == "queue" && (queue == "" || channel == "") || queue != "" && channel != queue {
				continue
			}
			if version == "" || compatibleContractVersion(version, Text(event, "version")) {
				matched = append(matched, event)
			}
		}
		if len(matched) != 1 {
			return nil, fmt.Errorf("%s link has no unique declared event matching target %s, channel %q and contract version %q", transport, target, queue, version)
		}
		return nil, validateAcceptedOutput(link, index, Text(matched[0], "payloadTypeId"))
	default:
		return nil, fmt.Errorf("cannot verify undeclared link transport %q", transport)
	}
}

// matchesWorkspaceRegistration assumes transport identifies the registration's
// section. It tests reachability independently of the caller's accepted values.
func matchesWorkspaceRegistration(link, registration Record, index Index, transport string) bool {
	if Text(link, "transport") != transport || Text(link, "toId") != Text(registration, "operationId") {
		return false
	}
	host := index.Items[Text(registration, "hostId")]
	if host["enabled"] != true || Text(host, "transport") != transport {
		return false
	}
	wanted := Text(link, "contractVersion")
	available := registrationContractVersion(registration, transport)
	return wanted == "" || available != "" && compatibleContractVersion(wanted, available)
}

func registrationContractVersion(registration Record, transport string) string {
	if explicit := Text(registration, "contractVersion"); explicit != "" || transport != "http" {
		return explicit
	}
	path, _ := registration["path"].(Record)
	if Text(path, "kind") != "literal" {
		return ""
	}
	absolute, rooted := strings.CutPrefix(Text(path, "value"), "/")
	if !rooted {
		return ""
	}
	first, _, _ := strings.Cut(absolute, "/")
	version, prefixed := strings.CutPrefix(first, "v")
	if prefixed && version != "" && strings.Trim(version, "0123456789") == "" {
		return version
	}
	return ""
}

func validateAcceptedOutput(link Record, index Index, typeID string) error {
	accepted, ok := link["accepts"].([]any)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	hasValues := false
	var visit func(string) error
	visit = func(id string) error {
		if id == "" || seen[id] {
			return nil
		}
		seen[id] = true
		item := index.Items[id]
		if item == nil {
			return fmt.Errorf("cannot verify accepted outputs of %s", typeID)
		}
		if values, ok := item["values"].([]any); ok {
			for _, value := range values {
				hasValues = true
				if !containsValue(accepted, value) {
					return fmt.Errorf("declared accepts omits an exposed output value in %s", id)
				}
			}
		}
		for _, key := range []string{"baseTypeId", "keyTypeId", "elementTypeId", "successTypeId"} {
			if err := visit(Text(item, key)); err != nil {
				return err
			}
		}
		for _, key := range []string{"argumentTypeIds", "memberTypeIds"} {
			for _, member := range stringList(item, key) {
				if err := visit(member); err != nil {
					return err
				}
			}
		}
		for _, field := range Rows(item, "fields") {
			if err := visit(Text(field, "typeId")); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(typeID); err != nil {
		return err
	}
	if !hasValues {
		return fmt.Errorf("cannot verify accepted outputs without declared finite values")
	}
	return nil
}

func compatibleContractVersion(wanted, available string) bool {
	wanted = strings.TrimPrefix(wanted, "v")
	available = strings.TrimPrefix(available, "v")
	if wanted == available {
		return true
	}
	major, _, _ := strings.Cut(available, ".")
	return wanted == major
}

// Impact accepts an application name or a service-qualified IR identifier.
// Artifact-level queries follow the validated graph across service boundaries.
func (workspace Workspace) Impact(name string) (Impact, error) {
	if strings.Contains(name, "/") {
		graph, err := workspace.Dependencies()
		if err != nil {
			return Impact{}, err
		}
		if !slices.ContainsFunc(graph.Nodes, func(node Node) bool { return node.ID == name }) {
			return Impact{}, fmt.Errorf("unknown workspace identifier %s", name)
		}
		return downstreamImpact(name, graph.Edges), nil
	}
	graph := Index{Items: map[string]Record{}, Graph: Graph{Edges: []Edge{}}}
	for _, service := range workspace.Services {
		id := Text(service.Model, "name")
		graph.Items[id] = service.Model
		for _, link := range Rows(service.Model, "links") {
			graph.Graph.Edges = append(graph.Graph.Edges, Edge{From: id, To: Text(link, "toService"), Kind: Text(link, "transport")})
		}
	}
	return graph.Impact(name)
}
