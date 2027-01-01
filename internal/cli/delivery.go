package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	runtimeDebug "runtime/debug"
	"strings"

	"github.com/techsavvyash/groot/internal/backendprotocol"
	"github.com/techsavvyash/groot/internal/delivery"
	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/internal/toolkit"
	"gopkg.in/yaml.v3"
)

func cliVersion() string { return toolkit.Version() }

func runVersion(args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
		return errors.New(usage)
	}
	if len(args) == 0 {
		fmt.Printf("groot %s (IR 1.0, 2.0; TypeScript protocol %d)\n", cliVersion(), backendprotocol.Version)
		return nil
	}
	return writeConfigJSON(map[string]any{"cliVersion": cliVersion(), "irVersions": []string{"1.0", "2.0"}, "typescriptProtocolVersion": backendprotocol.Version, "toolkitRevision": toolkit.CurrentRevision(), "runtimeABI": toolkit.RuntimeABI})
}

func runtimeVersion(manifest project.Manifest) (string, error) {
	if manifest.Language == "go" {
		for _, dependency := range buildDependencies() {
			if dependency.Path == "github.com/techsavvyash/groot/runtimes/go" {
				return dependency.Version, nil
			}
		}
		return "v0.0.0", nil
	}
	root, err := typeScriptFramework("")
	if err != nil {
		return "", err
	}
	capability, err := backendprotocol.Check(root)
	if err != nil {
		return "", err
	}
	return capability.RuntimeVersion, nil
}

func buildDependencies() []*runtimeDebug.Module {
	if info, ok := runtimeDebug.ReadBuildInfo(); ok {
		return info.Deps
	}
	return nil
}

func runDoctor(args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
		return errors.New(usage)
	}
	manifest, err := project.Load(".")
	if err != nil {
		return err
	}
	version, err := runtimeVersion(manifest)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	if err := toolkit.VerifyBundle(root, manifest.Language); err != nil {
		return err
	}
	if manifest.Language == "go" {
		data, err := exec.Command("go", "env", "GOVERSION").Output()
		if err != nil || !strings.HasPrefix(string(data), "go1.") {
			return errors.New("Go 1.25 or newer is required")
		}
		var minor int
		if _, err := fmt.Sscanf(string(data), "go1.%d", &minor); err != nil || minor < 25 {
			return errors.New("Go 1.25 or newer is required")
		}
		if err := verify(false, false); err != nil {
			return err
		}
	} else {
		if err := verifyTypeScriptRuntime(root, version); err != nil {
			return err
		}
		if err := checkTypeScript(false, manifest, modelEvidence{}); err != nil {
			return err
		}
	}
	if err := checkTrackedContracts(manifest); err != nil {
		return err
	}
	model, err := fullModel(".")
	if err != nil {
		return err
	}
	if err := delivery.Verify(root, manifest.Language, manifest.Name, cliVersion(), version, model); err != nil {
		return err
	}
	if len(args) == 1 {
		return writeConfigJSON(map[string]any{"valid": true, "runtimeVersion": version, "cliVersion": cliVersion(), "irVersions": []string{"1.0", "2.0"}})
	}
	fmt.Printf("Groot %s and %s runtime %s are compatible\n", cliVersion(), manifest.Language, version)
	return nil
}

func packageProject(manifest project.Manifest, requested map[string]string) error {
	model, err := fullModel(".")
	if err != nil {
		return err
	}
	pins, err := modelquery.ProviderChoices(model, requested)
	if err != nil {
		return err
	}
	version, err := runtimeVersion(manifest)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	if err := toolkit.VerifyBundle(root, manifest.Language); err != nil {
		return err
	}
	fingerprint, err := delivery.SourceDigest(root, manifest.Language)
	if err != nil {
		return err
	}

	workspace, err := project.NewStage(root.Name(), "build-")
	if err != nil {
		return err
	}
	defer workspace.Close()
	stage := workspace.Dir
	meta := delivery.Metadata{Providers: pins, Version: 1, CLI: cliVersion(), IR: "2.0", Runtime: version, Language: manifest.Language, Project: manifest.Name, SourceSHA256: fingerprint}
	profile, err := yaml.Marshal(manifest)
	if err != nil {
		return err
	}
	profileFile := filetree.ExistingFile(profile, 0644)
	var assets map[string]filetree.File
	if manifest.Language == "go" {
		var target struct{ GOOS, GOARCH string }
		environment, err := exec.Command("go", "env", "-json", "GOOS", "GOARCH").Output()
		if err != nil || json.Unmarshal(environment, &target) != nil || target.GOOS == "" || target.GOARCH == "" {
			return errors.New("could not determine the Go build target")
		}
		name := "service"
		if target.GOOS == "windows" {
			name += ".exe"
		}
		native := filepath.Join(stage, name)
		dir := "."
		if len(pins) > 0 {
			candidate, err := stageGoProviders(root, manifest, pins)
			if err != nil {
				return err
			}
			defer candidate.Close()
			dir = candidate.Dir
		}
		if err := runNativeCommand(dir, "go", "build", "-trimpath", "-buildvcs=false", "-o", native, "./cmd/service"); err != nil {
			return err
		}
		data, err := os.ReadFile(native)
		if err != nil {
			return err
		}
		file := filetree.ExistingFile(data, 0755)
		meta.Entrypoint = "dist/app/" + name
		meta.Target = target.GOOS + "/" + target.GOARCH
		assets = map[string]filetree.File{meta.Entrypoint: file, "dist/app/groot.yaml": profileFile}
		return publishBuild(root, manifest, meta, model, assets, map[string]filetree.File{name: file})
	}
	if err := verifyTypeScriptRuntime(root, version); err != nil {
		return err
	}
	meta.BackendProtocol = backendprotocol.Version
	meta.Entrypoint = "dist/app/index.js"
	if len(pins) > 0 {
		if err := compileTypeScriptProviders(root, manifest, stage, model, pins); err != nil {
			return err
		}
	} else if err := runNativeCommand(".", "node", filepath.Join("node_modules", "typescript", "bin", "tsc"), "--outDir", stage, "--sourceMap", "false", "--inlineSourceMap", "false", "--declarationMap", "false"); err != nil {
		return err
	}
	assets, err = delivery.TypeScriptAssets(root, stage, manifest.Name)
	if err != nil {
		return err
	}
	assets["dist/app/groot.yaml"] = profileFile
	compatibility := map[string]filetree.File{}
	for path, file := range assets {
		if mirror, ok := delivery.TypeScriptMirror(path); ok {
			compatibility[mirror] = file
		}
	}
	return publishBuild(root, manifest, meta, model, assets, compatibility)
}

func publishBuild(root *os.Root, manifest project.Manifest, meta delivery.Metadata, model map[string]any, assets, compatibility map[string]filetree.File) error {
	current, err := delivery.SourceDigest(root, meta.Language)
	if err != nil {
		return err
	}
	if current != meta.SourceSHA256 {
		return errors.New("project sources changed while building")
	}
	contracts, err := contractDocuments(manifest, ".")
	if err != nil {
		return err
	}
	tracked, err := hasTrackedContracts(root)
	if err != nil {
		return err
	}
	if tracked {
		if err := compareContracts(root, contracts); err != nil {
			return err
		}
	}
	return delivery.Publish(root, meta, model, assets, contracts, compatibility)
}

func verifyTypeScriptRuntime(root *os.Root, version string) error {
	local, err := toolkit.InstalledTypeScriptRuntime(root)
	if err != nil {
		return fmt.Errorf("Groot TypeScript runtime is unavailable. Run npm ci in the project: %w", err)
	}
	file, err := filetree.Read(root, filepath.Join(local, "package.json"))
	if err != nil {
		return err
	}
	var installed struct {
		Version string
		ABI     int `json:"grootRuntimeABI"`
	}
	if !file.Exists() || json.Unmarshal(file.Data, &installed) != nil || installed.Version == "" {
		return errors.New("installed TypeScript runtime is missing or differs from the backend runtime version")
	}
	if installed.ABI != 0 && installed.ABI != toolkit.RuntimeABI {
		return errors.New("unsupported installed TypeScript runtime ABI")
	}
	if local == filepath.FromSlash(toolkit.BundleDir+"/typescript") {
		return nil // The project link and its complete pinned contents were verified.
	}
	if installed.Version != version {
		return errors.New("installed TypeScript runtime differs from the framework runtime. Run npm ci in the project")
	}
	framework, err := typeScriptFramework("")
	if err != nil {
		return err
	}
	expected, err := delivery.RuntimeFilesDigest(filepath.Join(framework, "runtimes", "typescript", "dist"), "typescript")
	if err != nil {
		return err
	}
	actual, err := delivery.RuntimeFilesDigest(filepath.Join(root.Name(), local, "dist"), "typescript")
	if err != nil {
		return err
	}
	if actual != expected {
		return errors.New("installed TypeScript runtime build is stale. Build the framework runtime and run npm ci in the project")
	}
	return nil
}
