// Package toolkit locates a relocated Groot installation or development checkout.
package toolkit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Revision is supplied at link time by scripts/install.sh.
var Revision string

// Find prefers an explicit checkout, then a versioned installed toolkit, then
// the framework checkout associated with a development build.
func Find(explicit string) (string, error) {
	if explicit == "" {
		explicit = os.Getenv("GROOT_FRAMEWORK")
	}
	if explicit != "" {
		return valid(explicit)
	}
	if Revision != "" {
		binary, err := os.Executable()
		if err != nil {
			return "", err
		}
		binary, err = filepath.EvalSymlinks(binary)
		if err != nil {
			return "", err
		}
		path := filepath.Join(filepath.Dir(binary), "..", "lib", "groot", Revision)
		version, err := os.ReadFile(filepath.Join(path, "TOOLKIT_VERSION"))
		if err != nil || strings.TrimSpace(string(version)) != Revision {
			return "", errors.New("the installed Groot toolkit is missing or incompatible. Reinstall Groot or set GROOT_FRAMEWORK")
		}
		return valid(path)
	}
	_, source, _, ok := runtime.Caller(0)
	if ok {
		return valid(filepath.Join(filepath.Dir(source), "../.."))
	}
	return "", errors.New("set GROOT_FRAMEWORK or install a versioned Groot toolkit")
}

func valid(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(absolute, "runtimes", "go", "go.mod")); err != nil {
		if _, tsErr := os.Stat(filepath.Join(absolute, "backends", "typescript", "src", "scaffold.ts")); tsErr != nil {
			return "", fmt.Errorf("cannot find a Groot toolkit in %s", absolute)
		}
	}
	return absolute, nil
}
