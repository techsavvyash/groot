package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/runtimes/go/config"
)

type testOptions struct {
	all      bool
	selected map[string]string
}

func parseTests(args []string) (testOptions, error) {
	options := testOptions{selected: map[string]string{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--all-providers" {
			if options.all {
				return options, errors.New("provide --all-providers once")
			}
			options.all = true
			continue
		}
		var input string
		if arg == "--provider" {
			i++
			if i >= len(args) {
				return options, errors.New("--provider requires FAMILY=CANDIDATE")
			}
			input = args[i]
		} else if strings.HasPrefix(arg, "--provider=") {
			input = strings.TrimPrefix(arg, "--provider=")
		} else {
			return options, errors.New(usage)
		}
		id, candidate, ok := strings.Cut(input, "=")
		if !ok || id == "" || candidate == "" {
			return options, errors.New("--provider requires FAMILY=CANDIDATE")
		}
		if !strings.HasPrefix(id, "family:") {
			id = "family:" + id
		}
		if _, seen := options.selected[id]; seen {
			return options, fmt.Errorf("provider family %s specified twice", id)
		}
		options.selected[id] = candidate
	}
	if options.all && len(options.selected) > 0 {
		return options, errors.New("choose --all-providers or --provider")
	}
	return options, nil
}

func (options testOptions) matrix() ([][]string, error) {
	if !options.all && len(options.selected) == 0 {
		return [][]string{{"GROOT_ENV=test"}}, nil
	}
	model, err := fullModel(".")
	if err != nil {
		return nil, err
	}
	return options.providerMatrix(model)
}

func (options testOptions) providerMatrix(model modelquery.Record) ([][]string, error) {
	runs := [][]string{{"GROOT_ENV=test"}}
	found := map[string]bool{}
	for _, family := range modelquery.Rows(model, "families") {
		id := modelquery.Text(family, "id")
		wanted, selected := options.selected[id]
		if !selected && !options.all {
			continue
		}
		found[id] = true
		var candidates []string
		for _, candidate := range modelquery.Rows(family, "candidates") {
			name := modelquery.Text(candidate, "name")
			if options.all || name == wanted {
				candidates = append(candidates, name)
			}
		}
		if len(candidates) == 0 {
			return nil, fmt.Errorf("unknown candidate for %s", id)
		}
		slices.Sort(candidates)
		envKey := config.EnvironmentKey(modelquery.Text(family, "selectorKey"))
		expanded := make([][]string, 0, len(runs)*len(candidates))
		for _, run := range runs {
			for _, candidate := range candidates {
				expanded = append(expanded, append(slices.Clone(run), envKey+"="+candidate))
			}
		}
		runs = expanded
	}
	if len(found) != len(options.selected) && !options.all {
		return nil, errors.New("unknown provider family")
	}
	if options.all && len(found) == 0 {
		return nil, errors.New("no provider families are declared")
	}
	return runs, nil
}

func runTests(manifest project.Manifest, options testOptions) error {
	runs, err := options.matrix()
	if err != nil {
		return err
	}
	for _, overrides := range runs {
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
