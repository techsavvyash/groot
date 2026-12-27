package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	gomodel "github.com/techsavvyash/groot/backends/go/model"
	"github.com/techsavvyash/groot/internal/backendprotocol"
	"github.com/techsavvyash/groot/internal/configtool"
	"github.com/techsavvyash/groot/internal/deployment"
	"github.com/techsavvyash/groot/internal/fullmodel"
	"github.com/techsavvyash/groot/internal/irjson"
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
	evidence, err := modelEvidence{}.withFullModel(dir)
	return evidence.full, err
}

func decodeSnapshot(data []byte) (map[string]any, error) {
	var model map[string]any
	if err := irjson.Decode(data, &model); err != nil {
		return nil, err
	}
	return fullmodel.NormalizeAndValidate(model)
}

// A public baseline can refer to another service. An inspection produced
// for a particular staging directory must belong to that project.
func decodeInspection(data []byte, name, language string) (map[string]any, error) {
	model, err := decodeSnapshot(data)
	if err != nil {
		return nil, fmt.Errorf("invalid IR 2.0 inspection response: %w", err)
	}
	if err := fullmodel.ValidateNativeIdentity(model, name, language); err != nil {
		return nil, err
	}
	return model, nil
}

// Full validation enriches the source model. Keep the original native
// evidence for diagnostic checks within the same read-only phase.
type modelEvidence struct {
	full, native map[string]any
	review       *typeScriptReview
}

func (evidence modelEvidence) withFullModel(dir string) (modelEvidence, error) {
	manifest, err := project.Load(dir)
	if err != nil {
		return modelEvidence{}, err
	}
	definitions, err := configtool.Read(dir, manifest.Language)
	if err != nil {
		return modelEvidence{}, err
	}
	native := evidence.native
	switch manifest.Language {
	case "go":
		native, err = gomodel.Inspect(dir)
	case "typescript":
		if native == nil {
			native, err = inspectTypeScriptModel(dir)
		}
	}
	if err != nil {
		return modelEvidence{}, err
	}
	full, err := fullmodel.Build(dir, manifest.Name, manifest.Language, native, definitions)
	if err != nil {
		return modelEvidence{}, err
	}
	evidence.full = full
	if manifest.Language == "typescript" {
		evidence.native = native
	}
	return evidence, nil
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
	if err := irjson.Decode(data, &model); err != nil || model == nil {
		return nil, fmt.Errorf("invalid TypeScript IR 2.0 response")
	}
	return model, nil
}

func checkAuthoredModelAt(dir, language string) error {
	_, err := modelEvidence{}.checkAuthoredModel(dir, language)
	return err
}

func (evidence modelEvidence) checkAuthoredModel(dir, language string) (modelEvidence, error) {
	pattern := "internal/*/groot.model.yaml"
	if language == "typescript" {
		pattern = "src/modules/*/groot.model.yaml"
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return modelEvidence{}, err
	}
	defer root.Close()
	files, err := fs.Glob(root.FS(), pattern)
	if err != nil || len(files) == 0 {
		return evidence, err
	}
	return evidence.withFullModel(dir)
}
