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
			graph.Edges = append(graph.Edges, Edge{From: name + "/" + Text(link, "id"), To: to + "/" + target, Kind: Text(link, "transport")})
		}
	}
	return graph, errors.Join(problems...)
}

func (workspace Workspace) Impact(name string) (Impact, error) {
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
