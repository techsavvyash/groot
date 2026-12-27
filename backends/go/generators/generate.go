package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	projectmanifest "github.com/techsavvyash/groot/internal/project"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

type generation struct {
	root *os.Root
	dir  string
	path string
}

func openGeneration(dir string) (generation, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return generation{}, err
	}
	fail := func(err error) (generation, error) {
		_ = root.Close()
		return generation{}, err
	}
	file, err := filetree.Read(root, "go.mod")
	if err != nil {
		return fail(err)
	}
	path := modfile.ModulePath(file.Data)
	if err := module.CheckPath(path); err != nil {
		return fail(fmt.Errorf("generate from a Go service root: %w", err))
	}
	return generation{root: root, dir: dir, path: path}, nil
}

// GenerateAt applies a preflighted source change from the supplied project root.
func GenerateAt(root, kind, target string, args ...string) error {
	gen, err := openGeneration(root)
	if err != nil {
		return err
	}
	defer gen.root.Close()
	changes, err := gen.plan(kind, target, args)
	if err != nil {
		return err
	}
	for index, change := range changes {
		if !change.Old.Exists() || !change.New.Exists() || filepath.Ext(change.Path) != ".go" {
			continue
		}
		original, err := format.Source(change.Old.Data)
		if err != nil || !bytes.Equal(original, change.Old.Data) {
			// Keep unrelated handwritten formatting in existing declarations.
			continue
		}
		data, err := format.Source(change.New.Data)
		if err != nil {
			return fmt.Errorf("format generated update to %s: %w", change.Path, err)
		}
		changes[index].New = filetree.ExistingFile(data, change.New.Mode)
	}
	return filetree.Apply(gen.root, changes)
}

func (g generation) plan(kind, target string, args []string) ([]filetree.Change, error) {
	switch kind {
	case "module":
		if !namePattern.MatchString(target) {
			return nil, errors.New("module name must be lower-case kebab-case")
		}
		layout, err := g.layout(args, false)
		if err != nil {
			return nil, err
		}
		return g.createModule(target, layout)
	case "errors":
		if len(args) != 0 || !namePattern.MatchString(target) {
			return nil, errors.New("expected generate errors FEATURE")
		}
		return g.planErrors(target)
	case "config":
		if len(args) != 0 || !namePattern.MatchString(target) {
			return nil, errors.New("expected generate config FEATURE")
		}
		pkg, err := g.packageName(featureDir(target), "feature")
		if err != nil {
			return nil, err
		}
		return g.createFiles(featureDir(target), []source{{"config.go", fmt.Sprintf(`package %s

import c %q

// Config defines the deployment settings owned by this module.
var Config = c.Group(%q)
`, pkg, runtimeModule+"/config", target)}})
	}
	feature, name, ok := strings.Cut(target, "/")
	if !ok || !namePattern.MatchString(feature) || (kind == "error" && !errorSlug.MatchString(name)) || (kind != "error" && !namePattern.MatchString(name)) {
		return nil, errors.New("expected feature/name in lower-case kebab-case")
	}
	switch kind {
	case "error":
		return g.planError(feature, name, args)
	case "service":
		ports, err := parseServiceArgs(args)
		if err != nil {
			return nil, err
		}
		return g.planService(feature, name, ports)
	case "port":
		if len(args) == 1 && (args[0] == "inbound" || args[0] == "outbound") {
			return g.planPort(feature, name, args[0])
		}
		if len(args) == 3 && args[0] == "inbound" && args[1] == "--implementation" {
			return g.planBoundPort(feature, name, args[2])
		}
		return nil, errors.New("expected generate port inbound|outbound FEATURE/NAME [--implementation SERVICE]")

	case "adapter":
		opts, err := parseAdapterArgs(args)
		if err != nil {
			return nil, err
		}
		return g.planAdapter(feature, name, opts)
	case "http", "mcp":
		return g.planTransport(kind, feature, name, args)
	default:
		return nil, fmt.Errorf("unsupported Go generator %q", kind)
	}
}

func featureDir(feature string) string { return filepath.Join("internal", feature) }
func (g generation) featurePath(feature string) string {
	return g.path + "/internal/" + feature + "/"
}

func (g generation) layout(args []string, required bool) (string, error) {
	if len(args) == 0 && !required {
		manifest, err := projectmanifest.Load(g.dir)
		if err != nil {
			return "", err
		}
		return manifest.Generators.Module.Layout, nil
	}
	if len(args) != 2 || args[0] != "--layout" || (args[1] != "compact" && args[1] != "split") {
		return "", errors.New("use --layout compact or --layout split")
	}
	return args[1], nil
}

func (g generation) createFiles(base string, sources []source) ([]filetree.Change, error) {
	result := make([]filetree.Change, 0, len(sources))
	for _, source := range sources {
		path := filepath.Join(base, source.path)
		old, err := filetree.Read(g.root, path)
		if err != nil {
			return nil, err
		}
		if old.Exists() {
			return nil, fmt.Errorf("cannot create %s without overwriting existing files", path)
		}
		data := []byte(source.body)
		if filepath.Ext(source.path) == ".go" {
			data, err = format.Source(data)
			if err != nil {
				return nil, fmt.Errorf("format %s: %w", path, err)
			}
		}
		result = append(result, filetree.Change{Path: path, Old: old, New: filetree.ExistingFile(data, 0644)})
	}
	return result, nil
}

func (g generation) createModule(feature, layout string) ([]filetree.Change, error) {
	const module = "var Module = groot.Module{Name: %q, Services: Services}\n"
	const services = "var Services = groot.Services()\n"
	pkg, err := g.packageName(featureDir(feature), "feature")
	if err != nil {
		return nil, err
	}
	header := fmt.Sprintf("package %s\n\nimport groot %q\n\n", pkg, runtimeModule)
	files := []source{{"module.go", header + fmt.Sprintf(module, feature)}}
	if layout == "compact" {
		files[0].body += "\n" + services
	} else {
		files = append(files, source{"services.go", header + services})
	}
	changes, err := g.createFiles(featureDir(feature), files)
	if err != nil {
		return nil, err
	}
	app, err := g.applicationModuleChange(feature)
	if err != nil {
		return nil, err
	}
	return append(changes, app...), nil
}

func (g generation) planService(feature, name string, dependencies []string) ([]filetree.Change, error) {
	replacements := g.substitutions(feature, name)
	files := make([]source, 0, len(service))
	for _, file := range service {
		files = append(files, source{replacements.Replace(file.path), replacements.Replace(file.body)})
	}
	if len(dependencies) > 0 {
		outbound, _, err := g.outboundInterfaces(feature, dependencies)
		if err != nil {
			return nil, err
		}
		files[1].body, files[2].body = serviceWithDependencies(title(name), outbound, dependencies)
	}

	changes, err := g.createFiles(featureDir(feature), files)
	if err != nil {
		return nil, err
	}
	binding := providerBinding{
		constructorPath: g.featurePath(feature) + "app", constructorAlias: "app", constructor: "New" + title(name),
		portPath: g.featurePath(feature) + "ports/inbound", portAlias: "inbound", port: title(name),
	}
	module, err := g.planBinding(feature, binding)
	if err != nil {
		return nil, err
	}
	return append(changes, module...), nil
}

func (g generation) substitutions(feature, name string) *strings.Replacer {
	return strings.NewReplacer(
		"FEATURE_PATH", g.featurePath(feature), "ACTION", title(name), "FEATURE", feature, "SLUG", name,
		"TOOL_NAME", strings.ReplaceAll(feature+"_"+name, "-", "_"),
	)
}

// RefactorAt changes a module's physical profile without changing its bindings.
func RefactorAt(root, kind, target string, args ...string) error {
	if kind != "module" || !namePattern.MatchString(target) {
		return errors.New("expected refactor module FEATURE --layout compact|split")
	}
	gen, err := openGeneration(root)
	if err != nil {
		return err
	}
	defer gen.root.Close()
	layout, err := gen.layout(args, true)
	if err != nil {
		return err
	}
	changes, err := gen.planRefactor(target, layout)
	if err != nil {
		return err
	}
	return filetree.Apply(gen.root, changes)
}
