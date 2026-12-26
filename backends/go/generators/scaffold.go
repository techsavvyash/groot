// Package scaffold creates editable Go sources and derives the Wire entry point.
package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

const (
	repository    = "github.com/techsavvyash/groot"
	runtimeModule = repository + "/runtimes/go"
)

var namePattern = regexp.MustCompile("^[a-z][a-z0-9]*(-[a-z][a-z0-9]*)*$")

func title(name string) string {
	var out string
	for _, p := range strings.Split(name, "-") {
		out += strings.ToUpper(p[:1]) + p[1:]
	}
	return out
}

func write(path, content string) error {
	data := []byte(content)
	if strings.HasSuffix(path, ".go") {
		var err error
		data, err = format.Source(data)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// runtimeDir resolves the repository checkout to the standalone Go runtime.
func runtimeDir(root string) (string, error) {
	if root == "" {
		_, src, _, _ := runtime.Caller(0)
		root = filepath.Join(filepath.Dir(src), "../../..")
	}
	dir, err := filepath.Abs(filepath.Join(root, "runtimes", "go"))
	if err != nil {
		return "", err
	}
	if mod, _ := os.ReadFile(filepath.Join(dir, "go.mod")); modfile.ModulePath(mod) != runtimeModule {
		return "", errors.New("use --framework to specify the Groot checkout containing runtimes/go")
	}
	return dir, nil
}

func New(name, path, local string) error {
	if !namePattern.MatchString(name) {
		return errors.New("project name must be lower-case kebab-case")
	}
	if path == "" {
		path = "example.com/" + name
	}
	if path == repository || path == runtimeModule {
		return errors.New("service module path must differ from the Groot module path")
	}
	if err := module.CheckPath(path); err != nil {
		return err
	}
	local, err := runtimeDir(local)
	if err != nil {
		return err
	}
	if err := os.Mkdir(name, 0755); err != nil {
		return err
	}
	m := new(modfile.File)
	if err = m.AddModuleStmt(path); err != nil {
		return err
	}
	if err = m.AddGoStmt("1.25.0"); err != nil {
		return err
	}
	m.AddNewRequire(runtimeModule, "v0.0.0", false)
	m.AddNewRequire("github.com/goforj/wire", "v1.4.0", false)
	if err = m.AddTool("github.com/goforj/wire/cmd/wire"); err != nil {
		return err
	}
	if err = m.AddReplace(runtimeModule, "", local, ""); err != nil {
		return err
	}
	data, err := m.Format()
	if err != nil {
		return err
	}
	if err = write(filepath.Join(name, "go.mod"), string(data)); err != nil {
		return err
	}
	if err = write(filepath.Join(name, "cmd/service/main.go"), `package main
 import ("log"; groot "`+runtimeModule+`")
 func main(){if err:=groot.Run(buildApp);err!=nil{log.Fatal(err)}}
 `); err != nil {
		return err
	}
	if err = write(filepath.Join(name, "README.md"), "# "+name+"\n\nRun groot dev and visit /healthz. Add a service and both transports with\n\n    groot generate service "+name+"/quote\n    groot generate http "+name+"/quote\n    groot generate mcp "+name+"/quote\n    groot dev\n\nEdit the application service in internal/"+name+"/app. Keep business rules free of transport and database imports. Run groot check and go test ./... before sharing. This checkout uses a local Groot replace directive.\n"); err != nil {
		return err
	}
	if err = Injector(name, true); err != nil {
		return err
	}
	for _, args := range [][]string{{"mod", "tidy"}, {"tool", "wire", "gen", "-generate_command=go tool wire", "./cmd/service"}} {
		c := exec.Command("go", args...)
		c.Dir = name
		c.Env = append(os.Environ(), "GOWORK=off")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err = c.Run(); err != nil {
			return err
		}
	}
	return nil
}

func project(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return "", err
	}
	path := modfile.ModulePath(b)
	return path, module.CheckPath(path)
}

func Generate(kind, target string) error {
	feature, name, ok := strings.Cut(target, "/")
	if !ok || !namePattern.MatchString(feature) || !namePattern.MatchString(name) {
		return errors.New("expected feature/name in lower-case kebab-case")
	}
	path, err := project(".")
	if err != nil {
		return err
	}
	base := "internal/" + feature + "/"
	key := title(name)
	replace := strings.NewReplacer("FEATURE_PATH", path+"/"+base, "ACTION", key, "FEATURE", feature, "SLUG", name, "TOOL_NAME", strings.ReplaceAll(feature+"_"+name, "-", "_"))
	var files []source
	switch kind {
	case "service":
		files = service
	case "http", "mcp":
		if _, err = os.Stat(base + "providers_" + name + ".go"); errors.Is(err, os.ErrNotExist) {
			modules, err := declarations.Read(".")
			if err != nil {
				return err
			}
			if !inboundPorts(modules, path+"/"+base+"ports/inbound")[key] {
				return fmt.Errorf("generate service %s first", target)
			}
		} else if err != nil {
			return err
		}
		if kind == "http" {
			files = httpFiles
		} else {
			files = mcpFiles
		}
	default:
		return errors.New("expected service, http or mcp")
	}
	for _, file := range files {
		p := base + strings.ReplaceAll(file.path, "SLUG", name)
		if _, err = os.Lstat(p); !os.IsNotExist(err) {
			return fmt.Errorf("cannot create %s without overwriting existing files", p)
		}
	}
	if kind == "service" {
		apply, err := prepareServices(base, path+"/"+base, feature, key)
		if err != nil {
			return err
		}
		if err := apply(); err != nil {
			return err
		}
	}
	for _, file := range files {
		if err = write(base+strings.ReplaceAll(file.path, "SLUG", name), replace.Replace(file.body)); err != nil {
			return err
		}
	}
	return nil
}

const header = "// Code generated by Groot. DO NOT EDIT.\n"

// Injector derives one dependency per exposed service, even when both hosts use it.
func Injector(dir string, update bool) error {
	out := filepath.Join(dir, "cmd/service/wire.go")
	old, err := os.ReadFile(out)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && !bytes.HasPrefix(old, []byte(header)) {
		return nil
	} // handwritten injector
	path, err := project(dir)
	if err != nil {
		return err
	}
	modules, err := declarations.Read(dir)
	if err != nil {
		return err
	}
	var imports, providers, params, register strings.Builder
	aliases := map[string]string{}
	explicit := false
	features, err := os.ReadDir(filepath.Join(dir, "internal"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	i := 0
	for _, f := range features {
		if !f.IsDir() || !namePattern.MatchString(f.Name()) {
			continue
		}
		base := filepath.Join(dir, "internal", f.Name())
		entries, err := os.ReadDir(base)
		if err != nil {
			return err
		}
		pkg := path + "/internal/" + f.Name()
		used := map[string]bool{}
		j := 0
		declared := inboundPorts(modules, pkg+"/ports/inbound")
		names := map[string]bool{}
		for _, e := range entries {
			if name, ok := strings.CutPrefix(e.Name(), "providers_"); ok && strings.HasSuffix(name, ".go") {
				name = strings.TrimSuffix(name, ".go")
				if namePattern.MatchString(name) {
					names[name] = true
				}
			}
		}
		if len(declared) > 0 {
			for _, host := range []string{"httpapi", "mcp"} {
				handlers, err := os.ReadDir(filepath.Join(base, "adapters/inbound", host))
				if err != nil && !os.IsNotExist(err) {
					return err
				}
				for _, h := range handlers {
					if name, ok := strings.CutSuffix(h.Name(), ".go"); ok && namePattern.MatchString(name) && declared[title(name)] {
						if _, ok := names[name]; !ok {
							names[name] = false
						}
					}
				}
			}
		}
		ordered := make([]string, 0, len(names))
		for name := range names {
			ordered = append(ordered, name)
		}
		slices.Sort(ordered)
		for _, name := range ordered {
			key := title(name)
			for _, host := range []struct{ pkg, field string }{{"httpapi", "HTTP"}, {"mcp", "MCP"}} {
				_, err = os.Stat(filepath.Join(base, "adapters/inbound", host.pkg, name+".go"))
				if os.IsNotExist(err) {
					continue
				}
				if err != nil {
					return err
				}
				if !used[host.pkg] {
					fmt.Fprintf(&imports, "%s%d %q\n", host.pkg, i, pkg+"/adapters/inbound/"+host.pkg)
					aliases[pkg+"/adapters/inbound/"+host.pkg] = fmt.Sprintf("%s%d", host.pkg, i)
					used[host.pkg] = true
				}
				if !used["ports"] {
					fmt.Fprintf(&imports, "ports%d %q\n", i, pkg+"/ports/inbound")
					aliases[pkg+"/ports/inbound"] = fmt.Sprintf("ports%d", i)
					used["ports"] = true
				}
				if !used[key] {
					j++
					if names[name] {
						if !used["feature"] {
							fmt.Fprintf(&imports, "feature%d %q\n", i, pkg)
							aliases[pkg] = fmt.Sprintf("feature%d", i)
							used["feature"] = true
						}
						fmt.Fprintf(&providers, "feature%d.%sProviders,", i, key)
					} else {
						explicit = true
					}
					fmt.Fprintf(&params, ", dep%d_%d ports%d.%s", i, j, i, key)
					used[key] = true
				}
				fmt.Fprintf(&register, "%s%d.Register%s(rt.%s,dep%d_%d)\n", host.pkg, i, key, host.field, i, j)
			}
		}
		if used["ports"] {
			i++
		}
	}
	configFeatures, err := declarations.ConfigFeatures(dir)
	if err != nil {
		return err
	}
	set := ""
	var build string
	assembleParams := params.String()
	if len(configFeatures) > 0 {
		if _, err := declarations.ReadConfig(dir); err != nil {
			return err
		}
		build, err = configuredProviders(path, configFeatures, modules, aliases, &imports, providers.String())
		if err != nil {
			return err
		}
		assembleParams = ", _ grootConfig.Snapshot" + assembleParams
	} else {
		if explicit {
			set = providerSet(modules, aliases, &imports)
			providers.WriteString("declaredProviders,")
		}
		build = fmt.Sprintf(`func buildApp(cfg groot.Config)(*groot.Runtime,func(),error){
 wire.Build(%sassemble)
 return nil,nil,nil
 }`, providers.String())
	}
	src := fmt.Sprintf(header+`//go:build wireinject

 package main
 import ("github.com/goforj/wire";groot %q
 %s)
 %s
 %s
 func assemble(cfg groot.Config%s)(*groot.Runtime,error){
 rt,err:=groot.New(cfg)
 if err!=nil{return nil,err}
 %s
 return rt,nil
 }
 `, runtimeModule, imports.String(), set, build, assembleParams, register.String())

	data, err := format.Source([]byte(src))
	if err != nil {
		return err
	}
	if bytes.Equal(data, old) {
		return nil
	}
	if !update {
		return errors.New("stale cmd/service/wire.go: run groot wire")
	}
	if err = os.MkdirAll(filepath.Dir(out), 0755); err != nil {
		return err
	}
	return os.WriteFile(out, data, 0644)
}
