package declarations

import (
	"go/ast"
	"go/token"
	"go/types"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/runtimes/go/config"
)

var familyName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z][a-z0-9]*)*$`)

// Family is a statically validated selection of one provider for all its ports.
type Family struct {
	Name, SelectorKey string
	Ports             []Port
	Candidates        []Candidate
	Source            token.Position
}

type Candidate struct {
	Name string
	Provider
	ConfigPackage, ConfigName string
}

func (r reader) families(expr ast.Expr) ([]Family, error) {
	literal, ok := r.resolve(expr).(*ast.CompositeLit)
	if !ok {
		return nil, r.fail(expr, "expected a static []groot.ProviderFamily literal")
	}
	var result []Family
	for _, item := range literal.Elts {
		family, err := r.family(item)
		if err != nil {
			return nil, err
		}
		result = append(result, family)
	}
	return result, nil
}

func methodReceiver(call *ast.CallExpr) ast.Expr {
	return call.Fun.(*ast.SelectorExpr).X
}

func (r reader) family(expr ast.Expr) (Family, error) {
	var family Family
	selectCall, err := r.call(expr, "Select")
	if err != nil {
		return family, err
	}
	providers, err := r.call(methodReceiver(selectCall), "Providers")
	if err != nil {
		return family, err
	}
	ports, err := r.call(methodReceiver(providers), "As")
	if err != nil {
		return family, err
	}
	declare, err := r.call(methodReceiver(ports), "Family")
	if err != nil {
		return family, err
	}
	family.Source = r.pos(declare)
	cr := configReader{reader: r, tracked: make(map[types.Object]bool)}
	name, err := cr.string(declare.Args[0])
	if err != nil {
		return family, err
	}
	if !familyName.MatchString(name) {
		return family, r.fail(declare, "invalid family name")
	}
	family.Name = name
	if err := r.unique(declare, "family", r.PkgPath+"/"+name); err != nil {
		return family, err
	}
	if len(ports.Args) == 0 {
		return family, r.fail(ports, "provider family must expose at least one port")
	}
	declaredPorts, contracts, err := r.ports(ports.Args)
	if err != nil {
		return family, err
	}
	family.Ports = declaredPorts
	if len(providers.Args) == 0 {
		return family, r.fail(providers, "provider family must have at least one candidate")
	}
	seen := make(map[string]bool)
	for _, item := range providers.Args {
		candidate, err := r.candidate(item, contracts)
		if err != nil {
			return family, err
		}
		if seen[candidate.Name] {
			return family, r.fail(item, "duplicate provider family candidate %q", candidate.Name)
		}
		seen[candidate.Name] = true
		candidate.Ports = declaredPorts
		family.Candidates = append(family.Candidates, candidate)
	}
	selector, err := r.familySelector(selectCall.Args[0])
	if err != nil {
		return family, err
	}
	family.SelectorKey = selector.Key
	if r.familySites != nil {
		call, _, err := cr.staticCall(selectCall.Args[0])
		if err != nil {
			return family, err
		}
		r.familySites[family.Name] = familySite{providers: providers, selector: call}
	}
	if len(selector.Values) != len(seen) || slices.ContainsFunc(selector.Values, func(name string) bool { return !seen[name] }) {
		return family, r.fail(selectCall, "selector must declare each family candidate name")
	}
	return family, nil
}

func (r reader) candidate(expr ast.Expr, contracts []*types.Named) (Candidate, error) {
	var candidate Candidate
	if configured, err := r.call(expr, "Config"); err == nil {
		var reference types.Object
		switch target := ast.Unparen(configured.Args[0]).(type) {
		case *ast.Ident:
			reference = r.TypesInfo.Uses[target]
		case *ast.SelectorExpr:
			reference = r.TypesInfo.Uses[target.Sel]
		}
		if variable, ok := reference.(*types.Var); ok && variable.Pkg() != nil && variable.Parent() == variable.Pkg().Scope() {
			candidate.ConfigPackage, candidate.ConfigName = variable.Pkg().Path(), variable.Name()
		} else {
			return candidate, r.fail(configured, "candidate config must reference a package-level configuration group")
		}
		expr = methodReceiver(configured)
	}
	named, err := r.call(expr, "Named")
	if err != nil {
		return candidate, err
	}
	provide, err := r.call(methodReceiver(named), "Provide")
	if err != nil {
		return candidate, err
	}
	cr := configReader{reader: r, tracked: make(map[types.Object]bool)}
	name, err := cr.string(named.Args[0])
	if err != nil {
		return candidate, err
	}
	if !familyName.MatchString(name) {
		return candidate, r.fail(named, "invalid provider family candidate name")
	}
	provider, ptr, err := r.constructor(provide)
	if err != nil {
		return candidate, err
	}
	for _, port := range contracts {
		if !implements(ptr, port) {
			return candidate, r.fail(provide, "%s does not implement %s", ptr, port)
		}
	}
	candidate.Name, candidate.Provider = name, provider
	return candidate, nil
}

func (r reader) familySelector(expr ast.Expr) (config.Definition, error) {
	cr := configReader{
		reader:     r,
		tracked:    make(map[types.Object]bool),
		keys:       make(map[*ast.CallExpr]string),
		conditions: make(map[int]*ast.CallExpr),
	}
	selector, name, err := cr.staticCall(expr)
	if err != nil || name != "Provider" {
		return config.Definition{}, r.fail(expr, "family selector must be a static config.Provider declaration")
	}
	obj := r.Types.Scope().Lookup("Config")
	group := r.values[obj]
	if group == nil {
		return config.Definition{}, r.fail(expr, "family selector must be included in the module's Config")
	}
	if err := cr.group(group, "", ""); err != nil {
		return config.Definition{}, err
	}
	cr.tracked[obj] = true
	if err := cr.checkAssignments(); err != nil {
		return config.Definition{}, err
	}
	key := cr.keys[selector]
	for _, def := range cr.locals {
		if def.Key != key {
			continue
		}
		if def.Lifecycle != "startup" || def.Sensitive || def.When != nil {
			return config.Definition{}, r.fail(expr, "family selector must be unconditional, non-sensitive and startup-only")
		}
		if value, ok := def.Default.(string); def.Default != nil && (!ok || !slices.Contains(def.Values, value)) {
			return config.Definition{}, r.fail(expr, "family selector default must be a declared candidate")
		}
		return def, nil
	}
	return config.Definition{}, r.fail(expr, "family selector must be included in the module's Config")
}

// FamilyID is stable within the versioned graph.
func (f Family) FamilyID(module string) string {
	return "family:" + module + "/" + f.Name
}

func (f Family) CandidateID(module, candidate string) string {
	return "provider:" + strings.Join([]string{module, f.Name, candidate}, "/")
}
