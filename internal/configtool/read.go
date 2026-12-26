// Package configtool implements static configuration tooling without starting the service.
package configtool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/runtimes/go/config"
)

// Read extracts and validates declarations from the project's native source.
func Read(dir, language string) ([]config.Definition, error) {
	var definitions []config.Definition
	var err error
	switch language {
	case "go":
		definitions, err = declarations.ReadConfig(dir)
	case "typescript":
		definitions, err = readTypeScript(dir)
	default:
		return nil, fmt.Errorf("unsupported configuration language")
	}
	if err != nil {
		return nil, err
	}
	if err := config.ValidateDefinitions(definitions); err != nil {
		return nil, err
	}
	if definitions == nil {
		definitions = []config.Definition{}
	}
	slices.SortFunc(definitions, func(left, right config.Definition) int {
		return strings.Compare(left.Key, right.Key)
	})
	return definitions, nil
}

func readTypeScript(dir string) ([]config.Definition, error) {
	root := os.Getenv("GROOT_FRAMEWORK")
	if root == "" {
		_, source, _, _ := runtime.Caller(0)
		root = filepath.Join(filepath.Dir(source), "../..")
	}
	script := filepath.Join(root, "backends", "typescript", "src", "config-cli.ts")
	var stderr bytes.Buffer
	cmd := exec.Command("node", script, dir)
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		if stderr.Len() == 0 {
			return nil, fmt.Errorf("read TypeScript configuration declarations: %w", err)
		}
		return nil, fmt.Errorf("read TypeScript configuration declarations: %s", strings.TrimSpace(stderr.String()))
	}
	var definitions []config.Definition
	if err := json.Unmarshal(data, &definitions); err != nil {
		return nil, fmt.Errorf("invalid TypeScript configuration declaration response")
	}
	return definitions, nil
}
