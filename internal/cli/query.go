package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/techsavvyash/groot/internal/deployment"
	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/fullmodel"
	"github.com/techsavvyash/groot/internal/live"
	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
)

func runQuery(command string, args []string) error {
	options := map[string]bool{}
	var positional []string
	environment := ""
	for i := range args {
		arg := args[i]
		if i > 0 && args[i-1] == "--env" {
			continue
		}
		switch arg {
		case "--env":
			if i+1 >= len(args) || environment != "" || strings.HasPrefix(args[i+1], "-") {
				return errors.New(usage)
			}
			environment = args[i+1]
		case "--json", "--mermaid":
			options[arg] = true
		default:
			if strings.HasPrefix(arg, "-") {
				return errors.New(usage)
			}
			positional = append(positional, arg)
		}
	}
	if options["--json"] && options["--mermaid"] {
		return errors.New(usage)
	}
	if command == "workspace" {
		return runWorkspace(positional, options)
	}
	if command == "impact" && len(positional) == 2 && positional[0] == "application" {
		workspace, err := modelquery.ReadWorkspace(".", fullModel)
		if err != nil {
			return err
		}
		result, err := workspace.Impact(positional[1])
		if err != nil {
			return err
		}
		return writeConfigJSON(result)
	}
	if environment != "" && (command != "graph" || options["--mermaid"]) {
		return errors.New(usage)
	}
	valid := false
	switch command {
	case "graph":
		valid = len(positional) == 0 || len(positional) == 2 && positional[0] == "workflow"
	case "impact":
		valid = len(positional) == 1 || len(positional) == 2 && positional[0] == "port"
	case "context":
		valid = len(positional) == 1
	case "storage":
		valid = (len(positional) == 1 || len(positional) == 2) && positional[0] == "check"
	}
	if !valid || command != "graph" && options["--mermaid"] {
		return errors.New(usage)
	}
	model, err := fullModel(".")
	if err != nil {
		return err
	}
	if command == "storage" {
		var selected []string
		if len(positional) == 2 {
			filtered, err := modelquery.SelectStorage(model, positional[1])
			if err != nil {
				return err
			}
			selected = append(selected, filtered)
		}
		if err := modelquery.CheckStorage(".", model, selected...); err != nil {
			return err
		}
		if options["--json"] {
			return writeConfigJSON(map[string]bool{"valid": true})
		}
		fmt.Println("Storage contracts are valid")
		return nil
	}
	index := modelquery.Build(model)
	switch command {
	case "graph":
		graph := index.Graph
		if len(positional) == 2 {
			id, err := index.Resolve("workflow", positional[1])
			if err != nil {
				return err
			}
			graph = modelquery.WorkflowGraph(index.Items[id])
		}
		if options["--mermaid"] {
			fmt.Print(modelquery.Mermaid(graph))
			return nil
		}
		if environment != "" {
			report, err := resolveDeployment(environment, model)
			if err != nil {
				return err
			}
			return writeConfigJSON(map[string]any{"graph": graph, "deployment": report})
		}
		return writeConfigJSON(graph)
	case "impact":
		kind, value := "operation", positional[0]
		if len(positional) == 2 {
			kind, value = "port", positional[1]
		}
		id, err := index.Resolve(kind, value)
		if err != nil {
			return err
		}
		result, err := index.Impact(id)
		if err != nil {
			return err
		}
		return writeConfigJSON(result)
	case "context":
		id, err := index.Resolve("operation", positional[0])
		if err != nil {
			return err
		}
		result, err := index.Context(id)
		if err != nil {
			return err
		}
		return writeConfigJSON(result)
	}
	return errors.New(usage)
}

func inspectSection(args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	var section string
	switch args[0] {
	case "service":
		section = "operations"
	case "module":
		section = "modules"
	case "provider", "providers":
		section = "providers"
	case "workflow":
		section = "workflows"
	case "errors":
		section = "errors"
	case "config":
		section = "configuration"
	default:
		return false, nil
	}
	id, environment := "", ""
	liveOnly := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--json" {
			continue
		}
		if arg == "--live" && section == "operations" && !liveOnly {
			liveOnly = true
			continue
		}
		if arg == "--env" && section == "providers" {
			i++
			if i >= len(args) || environment != "" || strings.HasPrefix(args[i], "-") {
				return true, errors.New(usage)
			}
			environment = args[i]
			continue
		}
		if id != "" || strings.HasPrefix(arg, "-") {
			return true, errors.New(usage)
		}
		id = arg
	}
	model, err := fullModel(".")
	if err != nil {
		return true, err
	}
	records := modelquery.Rows(model, section)
	if args[0] == "provider" && id == "" {
		return true, errors.New("inspect provider requires a provider ID or constructor")
	}
	if liveOnly && id == "" {
		return true, errors.New("--live requires a service operation identifier")
	}
	if id != "" {
		kind := map[string]string{"modules": "module", "operations": "operation", "providers": "provider", "workflows": "workflow", "errors": "error", "configuration": "config"}[section]
		index := modelquery.Build(model)
		resolved, err := index.Resolve(kind, id)
		if err != nil {
			return true, err
		}
		if !strings.HasPrefix(resolved, kind+":") {
			return true, fmt.Errorf("expected a %s identifier", kind)
		}
		item := index.Items[resolved]
		if liveOnly {
			return true, inspectLiveOperation(model, resolved, item)
		}
		if environment == "" {
			return true, writeConfigJSON(item)
		}
		records = []modelquery.Record{item}
	}
	if environment != "" {
		report, err := resolveDeployment(environment, model)
		if err != nil {
			return true, err
		}
		return true, writeConfigJSON(map[string]any{"providers": records, "families": report.Families})
	}
	return true, writeConfigJSON(records)
}

func resolveDeployment(environment string, model modelquery.Record) (deployment.Report, error) {
	manifest, err := project.Load(".")
	if err != nil {
		return deployment.Report{}, err
	}
	return deployment.Build(".", environment, manifest, model)
}

func runWorkspace(args []string, options map[string]bool) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "inspect", "graph", "check":
		if len(args) != 1 {
			return errors.New(usage)
		}
	case "impact":
		if len(args) != 2 {
			return errors.New(usage)
		}
	default:
		return errors.New(usage)
	}
	if options["--mermaid"] && args[0] != "graph" {
		return errors.New(usage)
	}
	workspace, err := modelquery.ReadWorkspace(".", fullModel)
	if err != nil {
		return err
	}
	if args[0] == "inspect" {
		return writeConfigJSON(workspace)
	}
	if args[0] == "impact" {
		report, err := workspace.Impact(args[1])
		if err != nil {
			return err
		}
		return writeConfigJSON(report)
	}
	graph, err := workspace.Dependencies()
	if err != nil {
		return err
	}
	if args[0] == "graph" {
		if options["--mermaid"] {
			fmt.Print(modelquery.Mermaid(graph))
			return nil
		}
		return writeConfigJSON(graph)
	}
	if options["--json"] {
		return writeConfigJSON(map[string]bool{"valid": true})
	}
	fmt.Printf("Workspace is valid (%d services)\n", len(workspace.Services))
	return nil
}

func runModelDiff(args []string) error {
	base, failOn := "", ""
	asJSON, workspace := false, false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "--json":
			asJSON = true
		case arg == "--workspace":
			workspace = true
		case arg == "--base" || arg == "--fail-on":
			index++
			if index >= len(args) || strings.HasPrefix(args[index], "--") {
				return errors.New(usage)
			}
			if arg == "--base" {
				base = args[index]
			} else {
				failOn = args[index]
			}
		case strings.HasPrefix(arg, "--base="):
			base = strings.TrimPrefix(arg, "--base=")
		case strings.HasPrefix(arg, "--fail-on="):
			failOn = strings.TrimPrefix(arg, "--fail-on=")
		default:
			return errors.New(usage)
		}
	}
	if base == "" || failOn != "" && failOn != "breaking" {
		return errors.New(usage)
	}
	var result modelquery.Diff
	if workspace {
		data, err := readBaselineBytes(base, []string{"groot.workspace.json", ".groot/workspace.json"})
		if err != nil {
			return err
		}
		previous, err := decodeWorkspaceBaseline(data)
		if err != nil {
			return err
		}
		current, err := modelquery.ReadWorkspace(".", fullModel)
		if err != nil {
			return err
		}
		result = modelquery.CompareWorkspaces(previous, current)
	} else {
		previous, sourceBaseline, err := readBaseline(base)
		if err != nil {
			return err
		}
		var current modelquery.Record
		if sourceBaseline {
			current, err = inspectCurrentSourceBaseline()
		} else {
			current, err = fullModel(".")
		}
		if err != nil {
			return err
		}
		result = modelquery.Compare(previous, current)
	}
	if asJSON {
		if err := writeConfigJSON(result); err != nil {
			return err
		}
	} else {
		for _, change := range result.Changes {
			level := "change"
			if change.Breaking {
				level = "breaking"
			}
			fmt.Printf("%s %s %s: %s\n", level, change.Section, change.ID, change.Change)
		}
		if len(result.Changes) == 0 {
			fmt.Println("No compatibility changes")
		}
	}
	if result.Breaking && failOn == "breaking" {
		return errors.New("breaking compatibility changes detected")
	}
	return nil
}

func readBaseline(source string) (map[string]any, bool, error) {
	data, err := readBaselineBytes(source, []string{"groot.ir.json", ".groot/ir.json", "dist/groot/ir.json"})
	var historical *missingCommittedBaseline
	if errors.As(err, &historical) && historical.allowSource {
		model, err := inspectCommittedBaseline(historical.commit)
		return model, true, err
	}
	if err != nil {
		return nil, false, err
	}
	model, err := decodeBaseline(data)
	return model, false, err
}

func readBaselineBytes(source string, files []string) ([]byte, error) {
	base := filepath.Base(source)
	if base != "." && base != ".." {
		root, err := os.OpenRoot(filepath.Dir(source))
		if err == nil {
			file, readErr := filetree.Read(root, base)
			root.Close()
			if readErr != nil {
				return nil, readErr
			}
			if file.Exists() {
				return file.Data, nil
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	ref, file, explicit := strings.Cut(source, ":")
	if ref == "" || strings.HasPrefix(ref, "-") {
		return nil, errors.New("invalid baseline Git reference")
	}
	revision, err := baselineGit("rev-parse", "--verify", "--end-of-options", ref+"^{commit}").Output()
	if err != nil {
		return nil, errors.New("baseline must be an IR file or Git reference")
	}
	commit := strings.TrimSpace(string(revision))
	if explicit {
		if !filepath.IsLocal(file) || file != path.Clean(file) || file == "." || strings.Contains(file, "\\") {
			return nil, errors.New("invalid Git baseline snapshot path")
		}
		files = []string{file}
	} else {
		prefix, err := baselinePrefix()
		if err != nil {
			return nil, err
		}
		for i, candidate := range files {
			files[i] = prefix + candidate
		}
	}
	for _, candidate := range files {
		data, err := baselineGit("cat-file", "blob", commit+":"+candidate).Output()
		if err == nil {
			return data, nil
		}
	}
	return nil, &missingCommittedBaseline{commit: commit, allowSource: !explicit}
}

func decodeBaseline(data []byte) (map[string]any, error) {
	var model map[string]any
	shape := json.NewDecoder(strings.NewReader(string(data)))
	shape.UseNumber()
	if err := strictJSON(shape); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	if err := decoder.Decode(&model); err != nil {
		return nil, errors.New("invalid IR baseline JSON")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("baseline must contain one JSON document")
	}
	if err := fullmodel.Validate(model); err != nil {
		return nil, err
	}
	return fullmodel.Normalize(model)
}

func decodeWorkspaceBaseline(data []byte) (modelquery.Workspace, error) {
	var workspace modelquery.Workspace
	shape := json.NewDecoder(strings.NewReader(string(data)))
	shape.UseNumber()
	if err := strictJSON(shape); err != nil {
		return workspace, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&workspace); err != nil || workspace.Version != 1 || len(workspace.Services) == 0 {
		return workspace, errors.New("invalid workspace baseline, expected workspace inspect JSON")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return workspace, errors.New("baseline must contain one JSON document")
	}
	names, paths := map[string]bool{}, map[string]bool{}
	for i := range workspace.Services {
		service := &workspace.Services[i]
		if !filepath.IsLocal(service.Path) || filepath.Clean(service.Path) != service.Path || paths[service.Path] {
			return workspace, errors.New("workspace baseline contains an invalid or duplicate service path")
		}
		paths[service.Path] = true
		if err := fullmodel.Validate(service.Model); err != nil {
			return workspace, fmt.Errorf("validate baseline service %s: %w", service.Path, err)
		}
		model, err := fullmodel.Normalize(service.Model)
		if err != nil {
			return workspace, err
		}
		name := modelquery.Text(model, "name")
		if names[name] {
			return workspace, fmt.Errorf("duplicate baseline service %s", name)
		}
		names[name] = true
		service.Model = model
	}
	return workspace, nil
}

// strictJSON rejects duplicate object keys before the schema sees a map.
func strictJSON(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return errors.New("invalid IR baseline JSON")
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for decoder.More() {
		if delim == '{' {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return errors.New("invalid or duplicate IR baseline object member")
			}
			seen[name] = true
		}
		if err := strictJSON(decoder); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return errors.New("invalid IR baseline JSON")
	}
	return nil
}

func inspectLiveOperation(model modelquery.Record, id string, operation modelquery.Record) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	snapshot, err := live.Read(root, modelquery.Text(model, "name"), time.Now())
	if err != nil {
		return err
	}
	if err := live.CheckCatalog(snapshot, liveCatalog(model)); err != nil {
		return err
	}
	for _, record := range snapshot.Operations {
		if record.ID != id {
			continue
		}
		type summary struct {
			live.Operation
			SuccessRate       float64 `json:"successRate"`
			RequestsPerMinute int     `json:"requestsPerMinute"`
		}
		rate := 0.0
		if record.Requests > 0 {
			rate = float64(record.Success) / float64(record.Requests)
		}
		return writeConfigJSON(struct {
			Operation modelquery.Record `json:"operation"`
			Live      summary           `json:"live"`
			IRVersion string            `json:"irVersion,omitempty"`
			IRSHA256  string            `json:"irSha256,omitempty"`
		}{operation, summary{record, rate, record.Requests}, snapshot.IRVersion, snapshot.IRSHA256})
	}
	return errors.New("operation has no live development observations")
}
