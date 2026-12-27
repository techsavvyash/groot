// Package toolkit locates a relocated Groot installation or development checkout.
package toolkit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
)

// Revision is supplied at link time by scripts/install.sh.
var Revision string

// ReleaseVersion is supplied at link time for standalone release binaries.
var ReleaseVersion string

func releaseVersion() string {
	if ReleaseVersion != "" {
		return ReleaseVersion
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		return installedModuleVersion(info.Main)
	}
	return ""
}

func installedModuleVersion(main debug.Module) string {
	if main.Sum == "" || main.Version == "(devel)" {
		return ""
	}
	return main.Version
}

func CurrentRevision() string {
	if ReleaseVersion == "" && Revision != "" {
		return Revision
	}
	if releaseVersion() != "" {
		return digest(toolkitArchive)
	}
	return ""
}

func Version() string {
	if ReleaseVersion == "" && Revision != "" {
		return "0.0.0+" + Revision
	}
	if release := releaseVersion(); release != "" {
		return release
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "0.0.0-dev"
}

// Find prefers an explicit checkout, then a versioned installed toolkit, then
// the framework checkout associated with a development build.
func Find(explicit string) (string, error) {
	return find(explicit, "source", true)
}

func FindForLanguage(explicit, language string) (string, error) {
	if language == "typescript" {
		return find(explicit, "typescript", true)
	}
	return Find(explicit)
}

// FindOffline resolves TypeScript without downloading or building dependencies.
func FindOffline(language string) (string, error) {
	if language == "typescript" {
		return find("", "typescript", false)
	}
	return Find("")
}

func find(explicit, kind string, prepare bool) (string, error) {
	if explicit == "" {
		explicit = os.Getenv("GROOT_FRAMEWORK")
	}
	if explicit != "" {
		return valid(explicit)
	}
	if ReleaseVersion == "" && Revision != "" {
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
	if releaseVersion() != "" {
		return embeddedToolkit(kind, prepare)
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
