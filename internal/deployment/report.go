// Package deployment resolves static route and tool expressions against a
// validated configuration snapshot without constructing application resources.
package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/runtimes/go/config"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

type Host struct {
	ID        string `json:"id"`
	Transport string `json:"transport"`
	Enabled   bool   `json:"enabled"`
	Profile   string `json:"profile"`
}

type Registration struct {
	ID          string `json:"id"`
	HostID      string `json:"hostId"`
	OperationID string `json:"operationId"`
	Method      string `json:"method,omitempty"`
	Path        string `json:"path,omitempty"`
	Name        string `json:"name,omitempty"`
}

type Selection struct {
	ID         string `json:"id"`
	Key        string `json:"key"`
	Candidate  string `json:"candidate"`
	ProviderID string `json:"providerId"`
	Source     string `json:"source"`
}

type Report struct {
	Name          string               `json:"name"`
	Environment   string               `json:"environment"`
	Hosts         []Host               `json:"hosts"`
	Routes        []Registration       `json:"routes"`
	Tools         []Registration       `json:"tools"`
	Families      []Selection          `json:"families"`
	Configuration []config.Explanation `json:"configuration"`
}

func Build(root, environment string, manifest project.Manifest, model modelquery.Record) (Report, error) {
	report := Report{Name: manifest.Name, Environment: environment, Hosts: []Host{}, Routes: []Registration{}, Tools: []Registration{}, Families: []Selection{}}
	selected, err := transport.ResolveProfile(manifest.Transports.HTTP.Enabled, manifest.Transports.MCP.Enabled)
	if err != nil {
		return report, err
	}
	data, err := json.Marshal(model["configuration"])
	if err != nil {
		return report, errors.New("invalid configuration declaration projection")
	}
	var definitions []config.Definition
	if err := json.Unmarshal(data, &definitions); err != nil {
		return report, errors.New("invalid configuration declaration projection")
	}
	directory := manifest.Config.Directory
	if value := os.Getenv("GROOT_CONFIG_DIRECTORY"); value != "" {
		directory = value
	}
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(root, directory)
	}
	store, err := config.Load(context.Background(), definitions, config.Options{Dir: directory, Env: environment, Strict: true})
	if err != nil {
		return report, err
	}
	snapshot := store.Snapshot()
	report.Configuration = snapshot.Explanations()
	settings := map[string]config.Definition{}
	for _, definition := range definitions {
		settings[definition.Key] = definition
	}
	hosts := map[string]Host{}
	hasHTTP, hasMCP := false, false
	for _, item := range modelquery.Rows(model, "hosts") {
		host := Host{ID: modelquery.Text(item, "id"), Transport: modelquery.Text(item, "transport"), Profile: environment}
		host.Enabled, _ = item["enabled"].(bool)
		switch host.Transport {
		case "http":
			hasHTTP = true
			host.Enabled = selected.HTTP
		case "mcp":
			hasMCP = true
			host.Enabled = selected.MCP
		}
		if host.Profile == "" {
			host.Profile = modelquery.Text(item, "profile")
		}
		report.Hosts = append(report.Hosts, host)
		hosts[host.ID] = host
	}
	if selected.HTTP && !hasHTTP {
		return report, errors.New("deployment enables http but the application does not declare that host")
	}
	if selected.MCP && !hasMCP {
		return report, errors.New("deployment enables mcp but the application does not declare that host")
	}

	seen := map[string]string{}
	for _, section := range []string{"routes", "tools"} {
		for _, row := range modelquery.Rows(model, section) {
			registration := Registration{ID: modelquery.Text(row, "id"), HostID: modelquery.Text(row, "hostId"), OperationID: modelquery.Text(row, "operationId")}
			if !hosts[registration.HostID].Enabled {
				continue
			}
			key := "path"
			if section == "tools" {
				key = "name"
			}
			expression, _ := row[key].(modelquery.Record)
			value, err := resolve(expression, snapshot, settings)
			if err != nil {
				return report, fmt.Errorf("%s: %w", registration.ID, err)
			}
			identity := registration.HostID + "\x00"
			if section == "routes" {
				registration.Method, registration.Path = modelquery.Text(row, "method"), value
				normalized, ok := routeIdentity(value)
				if !ok {
					return report, fmt.Errorf("%s has an invalid route path", registration.ID)
				}
				identity += registration.Method + "\x00" + normalized
				report.Routes = append(report.Routes, registration)
			} else {
				if !toolName.MatchString(value) {
					return report, fmt.Errorf("%s has an invalid tool name", registration.ID)
				}
				registration.Name = value
				identity += value
				report.Tools = append(report.Tools, registration)
			}
			if previous := seen[identity]; previous != "" {
				return report, fmt.Errorf("deployment registration collision between %s and %s", previous, registration.ID)
			}
			seen[identity] = registration.ID
		}
	}
	for _, family := range modelquery.Rows(model, "families") {
		id, key := modelquery.Text(family, "id"), modelquery.Text(family, "selectorKey")
		explanation, ok := snapshot.Explain(key)
		value, stringValue := explanation.Value.(string)
		if !ok || !explanation.Present || explanation.Sensitive || !stringValue {
			return report, fmt.Errorf("%s is missing an active selector", id)
		}
		selected := ""
		for _, candidate := range modelquery.Rows(family, "candidates") {
			if modelquery.Text(candidate, "name") == value {
				selected = modelquery.Text(candidate, "providerId")
				break
			}
		}
		if selected == "" {
			return report, fmt.Errorf("%s has no candidate for its active selector", id)
		}
		report.Families = append(report.Families, Selection{ID: id, Key: key, Candidate: value, ProviderID: selected, Source: explanation.Source})
	}
	return report, nil
}

func resolve(expression modelquery.Record, snapshot config.Snapshot, definitions map[string]config.Definition) (string, error) {
	switch modelquery.Text(expression, "kind") {
	case "literal":
		value, ok := expression["value"].(string)
		if ok {
			return value, nil
		}
	case "config":
		key := modelquery.Text(expression, "key")
		def, ok := definitions[key]
		if !ok || def.Sensitive || def.Lifecycle != "startup" {
			return "", errors.New("registration requires a non-sensitive startup configuration key")
		}
		explanation, ok := snapshot.Explain(key)
		value, isString := explanation.Value.(string)
		if ok && explanation.Present && isString {
			return value, nil
		}
		return "", errors.New("registration configuration must supply a string")
	case "concat":
		var value strings.Builder
		for _, part := range modelquery.Rows(expression, "parts") {
			component, err := resolve(part, snapshot, definitions)
			if err != nil {
				return "", err
			}
			value.WriteString(component)
		}
		return value.String(), nil
	}
	return "", errors.New("registration expression cannot be resolved to a string")
}

var toolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
var parameter = regexp.MustCompile(`^\{[A-Za-z_][A-Za-z0-9_]*(\.\.\.)?\}$`)

func routeIdentity(path string) (string, bool) {
	if transport.ReservedPath(path) || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#\\") || strings.Contains(path, "//") {
		return "", false
	}
	parts := strings.Split(path, "/")
	for index, part := range parts {
		if part == "." || part == ".." {
			return "", false
		}
		if strings.ContainsAny(part, "{}") {
			match := parameter.FindStringSubmatch(part)
			if match == nil || match[1] != "" && index != len(parts)-1 {
				return "", false
			}
			parts[index] = "{" + match[1] + "}"
			continue
		}
		decoded, err := url.PathUnescape(part)
		if err != nil || strings.ContainsAny(decoded, "/\\{} \t\n\r") || decoded == "." || decoded == ".." {
			return "", false
		}
		for _, character := range decoded {
			if character < 32 || character == 127 {
				return "", false
			}
		}
		parts[index] = decoded
	}
	return strings.Join(parts, "/"), true
}
