package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/fullmodel"
	"github.com/techsavvyash/groot/internal/modelquery"
)

func runQuery(command string, args []string) error {
	options := map[string]bool{}
	var positional []string
	for _, arg := range args {
		switch arg {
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
	if command == "graph" && len(positional) != 0 || command != "graph" && len(positional) != 1 ||
		command != "graph" && options["--mermaid"] || command == "storage" && positional[0] != "check" {
		return errors.New(usage)
	}
	model, err := fullModel(".")
	if err != nil {
		return err
	}
	if command == "storage" {
		if err := modelquery.CheckStorage(".", model); err != nil {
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
		if options["--mermaid"] {
			fmt.Print(modelquery.Mermaid(index.Graph))
			return nil
		}
		return writeConfigJSON(index.Graph)
	case "impact":
		result, err := index.Impact(positional[0])
		if err != nil {
			return err
		}
		return writeConfigJSON(result)
	case "context":
		result, err := index.Context(positional[0])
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
	case "providers":
		section = "providers"
	case "workflow":
		section = "workflows"
	case "errors":
		section = "errors"
	default:
		return false, nil
	}
	id := ""
	for _, arg := range args[1:] {
		if arg == "--json" {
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
	if id == "" {
		return true, writeConfigJSON(records)
	}
	for _, record := range records {
		if modelquery.Text(record, "id") == id {
			return true, writeConfigJSON(record)
		}
	}
	return true, fmt.Errorf("unknown identifier %s", id)
}

func runWorkspace(args []string, options map[string]bool) error {
	if len(args) != 1 {
		return errors.New(usage)
	}
	switch args[0] {
	case "inspect", "graph", "check":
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
	asJSON := false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "--json":
			asJSON = true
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
	previous, err := readBaseline(base)
	if err != nil {
		return err
	}
	current, err := fullModel(".")
	if err != nil {
		return err
	}
	result := modelquery.Compare(previous, current)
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

func readBaseline(source string) (map[string]any, error) {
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
				return decodeBaseline(file.Data)
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	ref, file, explicit := strings.Cut(source, ":")
	if ref == "" || strings.HasPrefix(ref, "-") {
		return nil, errors.New("invalid baseline Git reference")
	}
	revision, err := exec.Command("git", "rev-parse", "--verify", "--end-of-options", ref+"^{commit}").Output()
	if err != nil {
		return nil, errors.New("baseline must be an IR file or Git reference")
	}
	commit := strings.TrimSpace(string(revision))
	files := []string{"groot.ir.json", ".groot/ir.json", "dist/groot/ir.json"}
	if explicit {
		if !filepath.IsLocal(file) || file != path.Clean(file) || file == "." || strings.Contains(file, "\\") {
			return nil, errors.New("invalid Git baseline snapshot path")
		}
		files = []string{file}
	}
	for _, candidate := range files {
		data, err := exec.Command("git", "cat-file", "blob", commit+":"+candidate).Output()
		if err == nil {
			return decodeBaseline(data)
		}
	}
	return nil, errors.New("Git reference has no IR snapshot; provide REF:PATH")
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
