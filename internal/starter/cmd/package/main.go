// Command package stages native starter sources from the selected Git archive.
package main

import (
	"log"
	"os"

	"github.com/techsavvyash/groot/internal/starter"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatal("expected an installation staging directory")
	}
	if err := starter.Package(".", os.Args[1]); err != nil {
		log.Fatal(err)
	}
}
