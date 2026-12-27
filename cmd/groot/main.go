// Command groot scaffolds services and verifies their architecture and wiring.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/techsavvyash/groot/internal/cli"
)

func main() {
	if err := configureWorkspace(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := cli.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// A pinned app is a standalone module. When it is created inside another
// repository, automatic go.work discovery can hide the app from go list,
// or silently replace its local runtime. Respect an explicit workspace and
// one owned by the app. This only affects the CLI process and its children.
func configureWorkspace() error {
	if os.Getenv("GOWORK") != "" {
		return nil
	}
	if _, err := os.Lstat("go.work"); !os.IsNotExist(err) {
		return nil
	}
	for _, name := range []string{"groot.yaml", "go.mod", filepath.Join(".groot", "runtime", "manifest.json")} {
		info, err := os.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
	}
	return os.Setenv("GOWORK", "off")
}
