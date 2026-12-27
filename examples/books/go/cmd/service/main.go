package main

import (
	bootstrap "example.com/books/internal/bootstrap"
	groot "github.com/techsavvyash/groot/runtimes/go"
	"log"
)

func main() {
	if err := groot.RunApplication(bootstrap.Application, buildApp); err != nil {
		log.Fatal(err)
	}
}
