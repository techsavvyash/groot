package scaffold

import (
	"fmt"
	"go/ast"
	"go/token"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/internal/filetree"
)

type transportHost struct{ dir, field, pkg, qualifier, typ string }

var nativeHosts = []transportHost{
	{"httpapi", "HTTP", "github.com/danielgtaylor/huma/v2", "huma", "API"},
	{"mcp", "MCP", "github.com/modelcontextprotocol/go-sdk/mcp", "mcp", "Server"},
}

type registration struct {
	host     transportHost
	function string
	pkg      string
	ports    []string
	source   token.Position
}

func resolveRegistrations(g generation, feature string, explicit bool, module declarations.Module) ([]registration, error) {
	if !explicit {
		return registrations(g, feature)
	}
	var result []registration
	for _, item := range module.Registrations {
		host := nativeHosts[0]
		if item.Host == "mcp" {
			host = nativeHosts[1]
		}
		result = append(result, registration{host: host, function: item.Function, ports: item.Inputs, pkg: item.Package, source: item.Source})
	}
	sortRegistrations(result)
	return result, nil
}

func sortRegistrations(result []registration) {
	slices.SortFunc(result, func(a, b registration) int {
		if order := strings.Compare(a.function, b.function); order != 0 {
			return order
		}
		if order := strings.Compare(a.host.dir, b.host.dir); order != 0 {
			return order
		}
		return strings.Compare(a.pkg, b.pkg)
	})
}

func registrations(g generation, feature string) ([]registration, error) {
	var result []registration
	for _, host := range nativeHosts {
		dir := filepath.Join(featureDir(feature), "adapters", "inbound", host.dir)
		files, err := g.packageFiles(dir)
		if err != nil {
			return nil, err
		}
		known := make(map[string]registration)
		called := make(map[string]bool)
		for _, file := range files {
			image, err := filetree.Read(g.root, file)
			if err != nil {
				return nil, err
			}
			positions, parsed, err := parseSource(image.Data)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
			aliases := declaredImports(parsed)
			for _, spec := range parsed.Imports {
				if spec.Name == nil && spec.Path.Value == fmt.Sprintf("%q", host.pkg) {
					aliases[host.pkg] = host.qualifier
				}
			}
			for _, decl := range parsed.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Register") {
					continue
				}
				fields := fn.Type.Params.List
				if len(fields) == 0 || !selectorOf(fields[0].Type, aliases[host.pkg], host.typ) {
					continue
				}
				position := positions.Position(fn.Name.Pos())
				position.Filename = file
				entry := registration{source: position, host: host, function: fn.Name.Name, pkg: g.featurePath(feature) + "adapters/inbound/" + host.dir}
				for _, field := range fields[1:] {
					reference, ok := field.Type.(*ast.SelectorExpr)
					if !ok {
						return nil, fmt.Errorf("%s: %s requires an unsupported dependency type", file, fn.Name)
					}
					var port string
					switch {
					case selectorOf(reference, aliases[g.featurePath(feature)+"ports/inbound"], reference.Sel.Name):
						port = reference.Sel.Name
					case selectorOf(reference, aliases[runtimeModule], "Config"):
						port = "@config"
					case selectorOf(reference, aliases[runtimeModule+"/config"], "Snapshot"):
						port = "@settings"
					default:
						return nil, fmt.Errorf("%s: %s can depend on the host, configuration or that module's inbound ports", file, fn.Name)
					}
					for range max(1, len(field.Names)) {
						entry.ports = append(entry.ports, port)
					}
				}
				if _, exists := known[entry.function]; exists {
					return nil, fmt.Errorf("%s: duplicate registration %s", file, entry.function)
				}
				known[entry.function] = entry
				if fn.Body != nil {
					ast.Inspect(fn.Body, func(node ast.Node) bool {
						if call, ok := node.(*ast.CallExpr); ok {
							if name, ok := call.Fun.(*ast.Ident); ok && strings.HasPrefix(name.Name, "Register") && name.Name != entry.function {
								called[name.Name] = true
							}
						}
						return true
					})
				}
			}
		}
		for name, entry := range known {
			if !called[name] {
				result = append(result, entry)
			}
		}
	}
	sortRegistrations(result)
	return result, nil
}

func selectorOf(expression ast.Expr, alias, symbol string) bool {
	if alias == "" {
		return false
	}
	if ptr, ok := expression.(*ast.StarExpr); ok {
		expression = ptr.X
	}
	selector, ok := expression.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != symbol {
		return false
	}
	id, ok := selector.X.(*ast.Ident)
	return ok && id.Name == alias
}
