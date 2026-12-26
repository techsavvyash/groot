package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/internal/configtool"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/runtimes/go/config"
)

const configUsage = "Usage: groot config list|schema|sync|validate|explain KEY|diff ENV ENV [--json] [--env ENV]"

type configOptions struct {
	command string
	args    []string
	env     string
	asJSON  bool
}

func parseConfig(args []string) (configOptions, error) {
	var options configOptions
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "--json":
			options.asJSON = true
		case arg == "--env":
			index++
			if index >= len(args) || strings.HasPrefix(args[index], "-") || args[index] == "" {
				return options, errors.New("--env requires an environment")
			}
			options.env = args[index]
		case strings.HasPrefix(arg, "--env="):
			options.env = strings.TrimPrefix(arg, "--env=")
			if options.env == "" {
				return options, errors.New("--env requires an environment")
			}
		case strings.HasPrefix(arg, "-"):
			return options, errors.New(configUsage)
		case options.command == "":
			options.command = arg
		default:
			options.args = append(options.args, arg)
		}
	}
	expected := 0
	switch options.command {
	case "list", "schema", "sync", "validate":
	case "explain":
		expected = 1
	case "diff":
		expected = 2
	default:
		return options, errors.New(configUsage)
	}
	if len(options.args) != expected {
		return options, errors.New(configUsage)
	}
	return options, nil
}

func runConfig(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println(configUsage)
		return nil
	}
	options, err := parseConfig(args)
	if err != nil {
		return err
	}
	err = executeConfig(".", options)
	if err != nil && options.asJSON {
		var diagnostic config.Diagnostic
		if !errors.As(err, &diagnostic) {
			diagnostic = config.Diagnostic{Message: err.Error()}
		}
		response := struct {
			Valid bool              `json:"valid"`
			Error config.Diagnostic `json:"error"`
		}{Error: diagnostic}
		if encodeErr := writeConfigJSON(response); encodeErr != nil {
			return encodeErr
		}
	}
	return err
}

func executeConfig(root string, options configOptions) error {
	manifest, err := project.Load(root)
	if err != nil {
		return err
	}
	definitions, err := configtool.Read(root, manifest.Language)
	if err != nil {
		return err
	}
	directory := filepath.Join(root, manifest.Config.Directory)
	switch options.command {
	case "list":
		if options.asJSON {
			return writeConfigJSON(definitions)
		}
		for _, def := range definitions {
			fmt.Printf("%s\t%s\t%s\t%s\n", def.Key, def.Type, def.Lifecycle, config.EnvironmentKey(def.Key))
		}
	case "schema":
		return writeConfigJSON(configtool.Schema(definitions))
	case "sync":
		result, err := configtool.Sync(root, manifest.Config.Directory, definitions)
		if err != nil {
			return err
		}
		if options.asJSON {
			return writeConfigJSON(result)
		}
		for _, key := range result.Added {
			fmt.Printf("Added %s to default.yaml\n", key)
		}
		for _, retired := range result.Obsolete {
			fmt.Printf("Obsolete key %s in %s\n", retired.Key, retired.File)
		}
		fmt.Println("Configuration files synchronized")
	case "validate", "explain":
		snapshot, err := loadConfig(directory, options.env, definitions)
		if err != nil {
			return err
		}
		if options.command == "validate" {
			if options.asJSON {
				return writeConfigJSON(struct {
					Valid bool `json:"valid"`
				}{Valid: true})
			}
			fmt.Println("Configuration is valid")
			return nil
		}
		item, ok := snapshot.Explain(options.args[0])
		if !ok {
			return config.Diagnostic{Message: "unknown configuration key"}
		}
		if options.asJSON {
			return writeConfigJSON(item)
		}
		fmt.Printf("%s = %s\n", item.Key, formatExplanation(item))
	case "diff":
		return diffConfig(directory, options, definitions)
	}
	return nil
}

func loadConfig(directory, env string, definitions []config.Definition) (config.Snapshot, error) {
	store, err := config.Load(context.Background(), definitions, config.Options{Dir: directory, Env: env, Strict: true})
	if err != nil {
		return config.Snapshot{}, err
	}
	return store.Snapshot(), nil
}

type configChange struct {
	Key    string             `json:"key"`
	Before config.Explanation `json:"before"`
	After  config.Explanation `json:"after"`
}

func diffConfig(directory string, options configOptions, definitions []config.Definition) error {
	before, err := loadConfig(directory, options.args[0], definitions)
	if err != nil {
		return err
	}
	after, err := loadConfig(directory, options.args[1], definitions)
	if err != nil {
		return err
	}
	changes := []configChange{}
	for _, previous := range before.Explanations() {
		next, _ := after.Explain(previous.Key)
		if previous.Source != next.Source || !before.EqualValue(after, previous.Key) {
			changes = append(changes, configChange{Key: previous.Key, Before: previous, After: next})
		}
	}
	if options.asJSON {
		return writeConfigJSON(changes)
	}
	for _, change := range changes {
		fmt.Printf("%s: %s -> %s\n", change.Key, formatExplanation(change.Before), formatExplanation(change.After))
	}
	return nil
}

func formatExplanation(item config.Explanation) string {
	if !item.Present {
		return "(unset)"
	}
	if item.Sensitive {
		return fmt.Sprintf("%s (%s)", config.Redacted, item.Source)
	}
	value, _ := json.Marshal(item.Value)
	return fmt.Sprintf("%s (%s)", value, item.Source)
}

func writeConfigJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
