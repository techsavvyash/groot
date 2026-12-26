// Command validate exercises the compiler's semantic validator against cases
// classified independently by check.py and the public JSON Schema.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/techsavvyash/groot/internal/ir"
)

func main() {
	var cases []struct {
		Name     string
		Valid    bool
		Document json.RawMessage
	}
	if err := json.NewDecoder(os.Stdin).Decode(&cases); err != nil {
		panic(err)
	}
	for _, c := range cases {
		var app ir.Application
		decoder := json.NewDecoder(bytes.NewReader(c.Document))
		decoder.DisallowUnknownFields()
		err := decoder.Decode(&app)
		if err == nil {
			err = app.Validate()
		}
		if (err == nil) != c.Valid {
			fmt.Fprintf(os.Stderr, "%s: expected valid=%t, got error %v\n", c.Name, c.Valid, err)
			os.Exit(1)
		}
	}
}
