package golang

import (
	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/internal/ir"
)

// Inspect reads explicit source declarations without invoking Wire or application code.
func Inspect(dir string) (ir.Application, error) {
	modules, err := declarations.Read(dir)
	if err != nil {
		return ir.Application{}, err
	}
	return declarations.Graph(modules)
}
