// Package configtool implements static configuration tooling without starting the service.
package configtool

import (
	"fmt"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/internal/backendprotocol"
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/toolkit"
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
	root, err := toolkit.FindForLanguage("", "typescript")
	if err != nil {
		return nil, err
	}
	data, err := backendprotocol.Call(root, "config", dir)
	if err != nil {
		return nil, err
	}
	var definitions []config.Definition
	if err := irjson.Decode(data, &definitions); err != nil || definitions == nil {
		return nil, fmt.Errorf("invalid TypeScript configuration declaration response")
	}
	return definitions, nil
}
