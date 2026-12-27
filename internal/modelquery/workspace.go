package modelquery

import (
	"bytes"
	"errors"
	"fmt"
	"io"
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
		if !filepath.IsLocal(path) || path != filepath.Clean(path) || paths[path] {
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
		for _, link := range Rows(models[name], "links") {
			to := Text(link, "toService")
			target := Text(link, "toId")
			if indexes[to].Items[target] == nil {
				problems = append(problems, fmt.Errorf("%s links to unknown workspace target %s/%s", Text(link, "id"), to, target))
				continue
			}
			if err := validateWorkspaceLink(link, models[to], indexes[to]); err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", Text(link, "id"), err))
				continue
			}
			graph.Edges = append(graph.Edges, Edge{From: name + "/" + Text(link, "id"), To: to + "/" + target, Kind: Text(link, "transport")})
		}
	}
	return graph, errors.Join(problems...)
}

func validateWorkspaceLink(link, targetModel Record, index Index) error {
	target := Text(link, "toId")
	transport := Text(link, "transport")
	version := Text(link, "contractVersion")
	switch transport {
	case "http", "mcp":
		if !strings.HasPrefix(target, "operation:") {
			return fmt.Errorf("%s link target must be an operation", transport)
		}
		section := "routes"
		if transport == "mcp" {
			section = "tools"
		}
		matched := false
		for _, registration := range Rows(targetModel, section) {
			if Text(registration, "operationId") != target {
				continue
			}
			host := index.Items[Text(registration, "hostId")]
			if host["enabled"] != true || Text(host, "transport") != transport {
				continue
			}
			output := Text(registration, "outputTypeId")
			if output == "" {
				output = Text(index.Items[target], "outputTypeId")
			}
			if version == "" {
				matched = true
				if err := validateAcceptedOutput(link, index, output); err != nil {
					return err
				}
				continue
			}
			nativeVersion := Text(registration, "contractVersion")
			if nativeVersion == "" && transport == "http" {
				if expression, ok := registration["path"].(Record); ok {
					pathVersion, _ := strings.CutPrefix(strings.Split(strings.TrimPrefix(Text(expression, "value"), "/"), "/")[0], "v")
					if pathVersion != "" && strings.Trim(pathVersion, "0123456789") == "" {
						nativeVersion = pathVersion
					}
				}
			}
			if nativeVersion != "" && compatibleContractVersion(version, nativeVersion) {
				matched = true
				if err := validateAcceptedOutput(link, index, output); err != nil {
					return err
				}
			}
		}
		if matched {
			return nil
		}
		if version != "" {
			return fmt.Errorf("%s operation %s has no exposed contract matching version %s", transport, target, version)
		}
		return fmt.Errorf("%s operation %s is not exposed", transport, target)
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
			return fmt.Errorf("%s link requires an event or queue operation target", transport)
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
			return fmt.Errorf("%s link has no unique declared event matching target %s, channel %q and contract version %q", transport, target, queue, version)
		}
		return validateAcceptedOutput(link, index, Text(matched[0], "payloadTypeId"))
	default:
		return fmt.Errorf("cannot verify undeclared link transport %q", transport)
	}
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
		for _, key := range []string{"baseTypeId", "elementTypeId", "successTypeId"} {
			if err := visit(Text(item, key)); err != nil {
				return err
			}
		}
		for _, member := range stringList(item, "memberTypeIds") {
			if err := visit(member); err != nil {
				return err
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
