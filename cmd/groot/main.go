// Command groot scaffolds services and verifies their architecture and wiring.
package main

import (
	"fmt"
	"os"

	"github.com/techsavvyash/groot/internal/cli"
)

func main() {
	if err := cli.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
