package cli

import (
	"errors"
	"fmt"
	"iter"
	"os"
	"os/exec"
	"slices"

	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/runtimes/go/config"
)

func (options providerOptions) matrix() (iter.Seq[[]string], error) {
	if !options.all && len(options.selected) == 0 {
		return options.providerMatrix(nil)
	}
	model, err := fullModel(".")
	if err != nil {
		return nil, err
	}
	return options.providerMatrix(model)
}

// Only an explicit test matrix expands choices. Each distinct selector adds
// one axis, even when multiple families share it. Stream runs so a failing
// first test never needs to allocate the rest of a large matrix.
func (options providerOptions) providerMatrix(model modelquery.Record) (iter.Seq[[]string], error) {
	pins, err := modelquery.ProviderChoices(model, options.selected)
	if err != nil {
		return nil, err
	}
	var axes [][]string
	seen := map[string][]string{}
	for _, family := range modelquery.Rows(model, "families") {
		id := modelquery.Text(family, "id")
		choice, selected := pins[id]
		if !selected && !options.all {
			continue
		}
		key := config.EnvironmentKey(modelquery.Text(family, "selectorKey"))
		var values []string
		for _, candidate := range modelquery.Rows(family, "candidates") {
			name := modelquery.Text(candidate, "name")
			if options.all || name == choice {
				values = append(values, key+"="+name)
			}
		}
		if len(values) == 0 {
			return nil, fmt.Errorf("no candidates for %s", id)
		}
		slices.Sort(values)
		if prior, ok := seen[key]; ok {
			if !slices.Equal(prior, values) {
				return nil, fmt.Errorf("inconsistent candidates for %s", key)
			}
			continue
		}
		seen[key] = values
		axes = append(axes, values)
	}
	if options.all && len(axes) == 0 {
		return nil, errors.New("no provider families are declared")
	}
	return func(yield func([]string) bool) {
		run := make([]string, len(axes)+1)
		run[0] = "GROOT_ENV=test"
		var walk func(int) bool
		walk = func(n int) bool {
			if n == len(axes) {
				return yield(slices.Clone(run))
			}
			for _, value := range axes[n] {
				run[n+1] = value
				if !walk(n + 1) {
					return false
				}
			}
			return true
		}
		walk(0)
	}, nil
}

func runTests(manifest project.Manifest, options providerOptions) error {
	runs, err := options.matrix()
	if err != nil {
		return err
	}
	for overrides := range runs {
		program, args := "go", []string{"test", "./..."}
		if manifest.Language == "typescript" {
			program, args = "npm", []string{"test"}
		}
		if program == "go" && (options.all || len(options.selected) > 0) {
			args = []string{"test", "-count=1", "./..."}
		}
		cmd := exec.Command(program, args...)
		cmd.Env = append(runtimeEnvironment(manifest), overrides...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	return nil
}
