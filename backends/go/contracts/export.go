// Package contracts calls native registrations in an isolated export process.
package contracts

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/techsavvyash/groot/backends/go/declarations"
	gomodel "github.com/techsavvyash/groot/backends/go/model"
	"github.com/techsavvyash/groot/backends/go/source"
	"github.com/techsavvyash/groot/internal/heimdallmap"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

type documents struct {
	OpenAPI json.RawMessage `json:"openapi"`
	Tools   json.RawMessage `json:"tools"`
}

var contractEnvironment = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// Export uses the same native registration functions as the running application.
// It uses an isolated process, with no deployment environment or listener.
func Export(root string) ([]byte, []byte, error) {
	return ExportForEnvironment(root, "")
}

// ExportForEnvironment resolves only public address keys for an explicitly
// selected deployment. The default export uses declaration defaults.
func ExportForEnvironment(root, environment string) (openapiJSON, toolsJSON []byte, err error) {
	if environment != "" && (!contractEnvironment.MatchString(environment) || environment == "local" || environment == "default") {
		return nil, nil, errors.New("invalid contract configuration environment")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, nil, err
	}
	manifest, err := project.Load(root)
	if err != nil {
		return nil, nil, err
	}
	src := declarations.SourceReader{Loader: new(source.Loader)}
	app, err := src.ReadApplication(root)
	if err != nil {
		return nil, nil, err
	}
	if environment != "" {
		profile, err := transport.ResolveProfile(manifest.Transports.HTTP.Enabled, manifest.Transports.MCP.Enabled)
		if err != nil {
			return nil, nil, err
		}
		if app.Explicit {
			for _, host := range []struct {
				name    string
				enabled bool
			}{{"http", profile.HTTP}, {"mcp", profile.MCP}} {
				if host.enabled && !slices.Contains(app.Hosts, host.name) {
					return nil, nil, fmt.Errorf("deployment enables %s but the application does not declare that host", host.name)
				}
			}
		}
		manifest.Transports.HTTP.Enabled, manifest.Transports.MCP.Enabled = profile.HTTP, profile.MCP
	}
	plan, err := inspect(root, manifest, environment, src, false)
	if err != nil {
		return nil, nil, err
	}
	failures, err := gomodel.ErrorContractsWithLoader(root, &manifest.Transports, src.Loader)
	if err != nil {
		return nil, nil, err
	}
	var annotations []byte
	if len(failures) > 0 {
		annotations, err = json.Marshal(failures)
		if err != nil {
			return nil, nil, err
		}
	}
	workspace, err := project.NewStage(root, "contracts-")
	if err != nil {
		return nil, nil, err
	}
	defer workspace.Close()
	temp := workspace.Dir
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var accessContract heimdallmap.Contract
	if app.HeimdallAccess {
		accessContract, err = heimdallmap.Read(root, "go")
		if err != nil {
			return nil, nil, err
		}
	}
	binary, err := compile(ctx, root, temp, manifest, plan, string(annotations), app.ProtectedAccess, accessContract)
	if err != nil {
		return nil, nil, err
	}
	command := exec.CommandContext(ctx, binary)
	command.Dir = temp
	command.Env = []string{}
	data, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, errors.New("native contract export timed out")
		}
		return nil, nil, errors.New("native registration failed during export")
	}
	var result documents
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil || len(result.OpenAPI) == 0 || len(result.Tools) == 0 {
		return nil, nil, errors.New("native contract exporter returned invalid output")
	}
	var openapi map[string]json.RawMessage
	if err := json.Unmarshal(result.OpenAPI, &openapi); err != nil || openapi == nil {
		return nil, nil, errors.New("native contract exporter returned invalid OpenAPI")
	}
	if _, ok := openapi["paths"]; !ok {
		openapi["paths"] = json.RawMessage("{}")
		result.OpenAPI, err = json.Marshal(openapi)
		if err != nil {
			return nil, nil, err
		}
	}
	return result.OpenAPI, result.Tools, nil
}

// AccessOperations projects canonical HTTP and MCP permissions without
// invoking registration functions or executing any application code.
func AccessOperations(root string) ([]string, error) {
	return accessOperations(root, false)
}

// HeimdallOperations requires a statically declared Heimdall access policy.
func HeimdallOperations(root string) ([]string, error) {
	return accessOperations(root, true)
}

func accessOperations(root string, requireHeimdall bool) ([]string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	manifest, err := project.Load(root)
	if err != nil {
		return nil, err
	}
	src := declarations.SourceReader{Loader: new(source.Loader)}
	if requireHeimdall {
		app, err := src.ReadApplication(root)
		if err != nil {
			return nil, err
		}
		if !app.HeimdallAccess {
			return nil, errors.New("application does not declare a Heimdall access policy")
		}
	}
	manifest.Transports.HTTP.Enabled = true
	manifest.Transports.MCP.Enabled = true
	plan, err := inspect(root, manifest, "", src, true)
	if err != nil {
		return nil, err
	}
	if plan.accessOperations == nil {
		return []string{}, nil
	}
	return plan.accessOperations, nil
}

func compile(ctx context.Context, root, temp string, manifest project.Manifest, plan *registrationPlan, annotations string, protectedAccess bool, accessContract heimdallmap.Contract) (string, error) {
	actual := filepath.Join(temp, "export.go")
	if err := os.WriteFile(actual, []byte(program(manifest, plan.entries, annotations, protectedAccess, accessContract)), 0600); err != nil {
		return "", err
	}
	virtual := filepath.Join(root, "groot_contract_"+rand.Text()+".go")
	replacements := map[string]string{virtual: actual}
	for index, filename := range slices.Sorted(maps.Keys(plan.sources)) {
		target := filepath.Join(temp, fmt.Sprintf("source-%d.go", index))
		if err := os.WriteFile(target, plan.sources[filename], 0600); err != nil {
			return "", err
		}
		replacements[filename] = target
	}
	data, err := json.Marshal(map[string]map[string]string{"Replace": replacements})
	if err != nil {
		return "", err
	}
	overlay := filepath.Join(temp, "overlay.json")
	if err := os.WriteFile(overlay, data, 0600); err != nil {
		return "", err
	}
	binary := filepath.Join(temp, "groot-contract-export")
	command := exec.CommandContext(ctx, "go", "build", "-overlay", overlay, "-o", binary, virtual)
	command.Dir = root
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return "", errors.New("native contract build timed out")
		}
		return "", fmt.Errorf("build native contract export: %w", err)
	}
	return binary, nil
}
