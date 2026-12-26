package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	gomodel "github.com/techsavvyash/groot/backends/go/model"
	"github.com/techsavvyash/groot/internal/backendprotocol"
	"github.com/techsavvyash/groot/internal/configtool"
	"github.com/techsavvyash/groot/internal/deployment"
	"github.com/techsavvyash/groot/internal/fullmodel"
	"github.com/techsavvyash/groot/internal/project"
)

type inspectOptions struct {
	version string
	env     string
	json    bool
}

func parseInspect(args []string) (inspectOptions, error) {
	var options inspectOptions
	full := false
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--json":
			options.json = true
		case arg == "--full":
			full = true
		case arg == "--env":
			i++
			if i >= len(args) || options.env != "" || strings.HasPrefix(args[i], "-") || args[i] == "" {
				return options, errors.New("--env requires one environment")
			}
			options.env = args[i]
		case strings.HasPrefix(arg, "--env="):
			if options.env != "" || arg == "--env=" {
				return options, errors.New("--env requires one environment")
			}
			options.env = strings.TrimPrefix(arg, "--env=")
		case arg == "--ir-version":
			i++
			if i >= len(args) || options.version != "" {
				return options, errors.New("--ir-version requires one version")
			}
			options.version = args[i]
		case strings.HasPrefix(arg, "--ir-version="):
			if options.version != "" || arg == "--ir-version=" {
				return options, errors.New("--ir-version requires one version")
			}
			options.version = strings.TrimPrefix(arg, "--ir-version=")
		default:
			return options, errors.New(usage)
		}
	}
	if full {
		if options.version != "" && options.version != "2.0" {
			return options, errors.New("--full selects IR 2.0")
		}
		options.version = "2.0"
	}
	if options.version == "" {
		options.version = "1.0"
	}
	if options.version != "1.0" && options.version != "2.0" {
		return options, errors.New("supported IR versions are 1.0 and 2.0")
	}
	if options.env != "" && options.version != "2.0" {
		return options, errors.New("--env requires IR 2.0 inspection")
	}
	return options, nil
}

func inspectFull(environment string) error {
	model, err := fullModel(".")
	if err != nil {
		return err
	}
	if environment == "" {
		return writeConfigJSON(model)
	}
	manifest, err := project.Load(".")
	if err != nil {
		return err
	}
	report, err := deployment.Build(".", environment, manifest, model)
	if err != nil {
		return err
	}
	return writeConfigJSON(report)
}

func fullModel(dir string) (map[string]any, error) {
	manifest, err := project.Load(dir)
	if err != nil {
		return nil, err
	}
	definitions, err := configtool.Read(dir, manifest.Language)
	if err != nil {
		return nil, err
	}
	var native map[string]any
	switch manifest.Language {
	case "go":
		native, err = gomodel.Inspect(dir)
	case "typescript":
		native, err = inspectTypeScriptModel(dir)
	}
	if err != nil {
		return nil, err
	}
	return fullmodel.Build(dir, manifest.Name, manifest.Language, native, definitions)
}

func inspectTypeScriptModel(dir string) (map[string]any, error) {
	root, err := typeScriptFramework("")
	if err != nil {
		return nil, err
	}
	data, err := backendprotocol.Call(root, "model", dir)
	if err != nil {
		return nil, err
	}
	var model map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&model); err != nil {
		return nil, fmt.Errorf("invalid TypeScript IR 2.0 response")
	}
	return model, nil
}

func checkAuthoredModel(language string) error {
	pattern := "internal/*/groot.model.yaml"
	if language == "typescript" {
		pattern = "src/modules/*/groot.model.yaml"
	}
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) == 0 {
		return err
	}
	_, err = fullModel(".")
	return err
}
