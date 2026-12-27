// Command validate exercises the compiler's semantic validator against cases
// classified independently by the Python validators and public JSON Schemas.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/techsavvyash/groot/internal/fullmodel"
	"github.com/techsavvyash/groot/internal/ir"
	"github.com/techsavvyash/groot/internal/irjson"
)

func main() {
	var cases []struct {
		Version  string
		Name     string
		Valid    bool
		Document json.RawMessage
	}
	if err := json.NewDecoder(os.Stdin).Decode(&cases); err != nil {
		panic(err)
	}
	for _, c := range cases {
		var err error
		switch c.Version {
		case "", ir.Version:
			_, err = ir.Decode(c.Document)
		case "2.0":
			var model map[string]any
			if err = irjson.Decode(c.Document, &model); err == nil {
				err = fullmodel.Validate(model)
			}
		default:
			panic("unknown IR conformance version")
		}
		if (err == nil) != c.Valid {
			fmt.Fprintf(os.Stderr, "%s: expected valid=%t, got error %v\n", c.Name, c.Valid, err)
			os.Exit(1)
		}
	}
}
