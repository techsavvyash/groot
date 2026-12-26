package main

import (
	"log"

	"github.com/techsavvyash/groot/runtimes/go"
)

func main() {
	if err := groot.Run(buildApp); err != nil {
		log.Fatal(err)
	}
}
