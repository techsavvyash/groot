// Package upgrade updates the running Groot CLI. It never loads a service or
// modifies the runtime a service has pinned in its working tree.
package upgrade

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/toolkit"
	"golang.org/x/mod/semver"
)

type Status string

const (
	Current   Status = "current"
	Ahead     Status = "ahead"
	Available Status = "available"
	Upgraded  Status = "upgraded"
)

// Result describes the installation after the requested operation. For
// --check, CurrentVersion still refers to the running executable.
type Result struct {
	Status          Status `json:"status"`
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	PreviousVersion string `json:"previousVersion,omitempty"`
	Path            string `json:"path"`
	Platform        string `json:"platform"`
}

// Go run and go test can execute directly from the build cache. Never turn a
// temporary, shared build artifact into an installed release.
var transientBuild = regexp.MustCompile(`/(go-build[0-9]+/[^/]+/exe|[0-9a-f]{2}/[0-9a-f]{64}-d)/[^/]+$`)

func Run(ctx context.Context, checkOnly bool) (Result, error) {
	executable, err := os.Executable()
	if err != nil {
		return Result{}, fmt.Errorf("locate Groot executable: %w", err)
	}
	// Use the executable the OS started, even when PATH contains other
	// installations or the user invoked a symlink.
	path, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return Result{}, fmt.Errorf("resolve Groot executable: %w", err)
	}
	return run(ctx, releaseClient(), path, toolkit.Version(), runtime.GOOS+"-"+runtime.GOARCH, checkOnly)
}

func run(ctx context.Context, client *http.Client, path, current, platform string, checkOnly bool) (Result, error) {
	if !supported(platform) {
		return Result{}, fmt.Errorf("no standalone Groot release for %s", platform)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return Result{}, err
	}
	if !info.Mode().IsRegular() {
		return Result{}, errors.New("expected a regular Groot executable")
	}
	release, err := latest(ctx, client)
	if err != nil {
		return Result{}, err
	}
	result := Result{CurrentVersion: current, LatestVersion: release.Version, Path: path, Platform: platform}
	// A source install uses 0.0.0+<commit> rather than a release version.
	// Its first upgrade deliberately adopts the stable channel. Compare
	// actual version tags numerically, never the shared toolkit digest.
	if semver.IsValid(current) {
		switch semver.Compare(current, release.Version) {
		case 0:
			result.Status = Current
			return result, nil
		case 1:
			result.Status = Ahead
			return result, nil
		}
	}
	result.Status = Available
	if checkOnly {
		return result, nil
	}
	if transientBuild.MatchString(filepath.ToSlash(path)) {
		return Result{}, errors.New("run groot upgrade from an installed CLI, outside the Go build cache")
	}
	// A concurrent package installation may have replaced our executable
	// even before we acquired the directory lock.
	running, ok := debug.ReadBuildInfo()
	installed, err := buildinfo.ReadFile(path)
	if !ok || err != nil || installed.Path != running.Path || installed.Main.Path != running.Main.Path ||
		installed.Main.Version != running.Main.Version || installed.Main.Sum != running.Main.Sum {
		return Result{}, fmt.Errorf("the executable at %s does not match the running Groot build. Start Groot again", path)
	}
	original, err := fileSHA(path)
	if err != nil {
		return Result{}, err
	}
	err = install(ctx, path, info, original, release.SHA256[platform], func(ctx context.Context, stage string) error {
		if err := download(ctx, client, release, platform, stage); err != nil {
			return err
		}
		return probe(ctx, stage, release.Version)
	})
	if err != nil {
		return Result{}, fmt.Errorf("upgrade Groot at %s: %w", path, err)
	}
	result.Status = Upgraded
	result.PreviousVersion = current
	result.CurrentVersion = release.Version
	return result, nil
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func probe(ctx context.Context, stage, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, stage, "version", "--json")
	cmd.Dir = filepath.Dir(stage)
	cmd.Env = []string{}
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("start downloaded Groot: %w", err)
	}
	var report map[string]any
	if irjson.Decode(data, &report) != nil || report["cliVersion"] != version {
		return fmt.Errorf("downloaded Groot did not report the expected version %s", version)
	}
	return nil
}
