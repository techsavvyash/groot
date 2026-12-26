package model

import (
	"fmt"
	"go/types"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"golang.org/x/tools/go/packages"
)

const goRuntime = "github.com/techsavvyash/groot/runtimes/go"

func (r *reader) declareProviders(module declarations.Module) {
	for _, provider := range module.Providers {
		id := "provider:" + module.Name + "/" + provider.Concrete
		r.provider(id, module.Name, provider, false)
		for _, port := range provider.Ports {
			r.bindPort(r.port(port.Package, port.Name), id)
		}
	}
	for _, family := range module.Families {
		id := family.FamilyID(module.Name)
		ports := r.providerPorts(family.Ports)
		candidates := make([]row, 0, len(family.Candidates))
		for _, candidate := range family.Candidates {
			candidateID := family.CandidateID(module.Name, candidate.Name)
			entity := r.provider(candidateID, module.Name, candidate.Provider, true)
			var keys []string
			for key, def := range r.definitions {
				if def.When != nil && def.When.Key == family.SelectorKey && def.When.Equals == candidate.Name {
					keys = append(keys, key)
				}
			}
			if len(keys) > 0 {
				slices.Sort(keys)
				entity["configKeys"] = keys
			}
			candidates = append(candidates, row{"name": candidate.Name, "providerId": candidateID})
		}
		slices.SortFunc(candidates, func(a, b row) int { return strings.Compare(a["name"].(string), b["name"].(string)) })
		entity := row{
			"id": id, "moduleId": "module:" + module.Name, "portIds": ports, "selectorKey": family.SelectorKey,
			"candidates": candidates, "source": r.location(family.Source), "evidence": "declared",
		}
		r.rows["families"] = append(r.rows["families"], entity)
		for _, port := range ports {
			r.bindPort(port, id)
		}
	}
}

func (r *reader) bindPort(id, provider string) {
	if id == "" {
		r.incomplete["bindings"] = true
		return
	}
	if previous, exists := r.targets[id]; exists && previous != provider {
		r.targets[id] = ""
		r.diagnostic("GRT203", "error", "more than one provider binds this port", id, nil)
		return
	}
	r.targets[id] = provider
}

func (r *reader) providerPorts(ports []declarations.Port) []string {
	ids := make([]string, 0, len(ports))
	for _, port := range ports {
		id := r.port(port.Package, port.Name)
		if id == "" {
			r.incomplete["ports"] = true
			continue
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (r *reader) provider(id, module string, provider declarations.Provider, candidate bool) row {
	kind := "service"
	if strings.Contains(provider.Package, "/adapters/") {
		kind = "adapter"
	}
	if candidate {
		kind = "candidate"
	}
	entity := row{
		"id": id, "moduleId": "module:" + module, "constructor": provider.Package + "." + provider.Constructor,
		"scope": "application", "portIds": r.providerPorts(provider.Ports), "kind": kind,
		"source": row{"file": filepath.ToSlash(provider.File), "line": provider.Line}, "evidence": "declared",
	}
	if signature, _ := r.signature(provider); signature != nil {
		results := signature.Results()
		if results.Len() > 1 {
			_, cleanup := results.At(1).Type().(*types.Signature)
			entity["cleanup"] = cleanup
		}
	}
	if len(entity["portIds"].([]string)) > 0 {
		r.rows["providers"] = append(r.rows["providers"], entity)
	} else {
		r.incomplete["providers"] = true
	}
	return entity
}

func (r *reader) signature(provider declarations.Provider) (*types.Signature, *packages.Package) {
	pkg := r.packages[provider.Package]
	if pkg == nil {
		return nil, nil
	}
	if ctor, ok := pkg.Types.Scope().Lookup(provider.Constructor).(*types.Func); ok {
		return ctor.Signature(), pkg
	}
	return nil, pkg
}

func (r *reader) readRequirements(module declarations.Module) {
	for _, provider := range module.Providers {
		id := "provider:" + module.Name + "/" + provider.Concrete
		r.constructorRequirements(id, provider)
	}
	for _, family := range module.Families {
		for _, candidate := range family.Candidates {
			r.constructorRequirements(family.CandidateID(module.Name, candidate.Name), candidate.Provider)
		}
	}
}

func (r *reader) constructorRequirements(consumer string, provider declarations.Provider) {
	signature, pkg := r.signature(provider)
	if signature == nil {
		r.incomplete["requirements"] = true
		return
	}
	seen := make(map[string]int)
	for index := 0; index < signature.Params().Len(); index++ {
		param := signature.Params().At(index)
		named, namedType := types.Unalias(param.Type()).(*types.Named)
		if !namedType || named.Obj().Pkg() == nil {
			r.incomplete["requirements"] = true
			continue
		}
		pkgPath, name := named.Obj().Pkg().Path(), named.Obj().Name()
		if pkgPath == goRuntime+"/config" && name == "Snapshot" || pkgPath == goRuntime && name == "Config" {
			continue
		}
		if !types.IsInterface(named) {
			r.incomplete["requirements"] = true
			continue
		}
		id := r.port(pkgPath, name)
		if id == "" {
			r.incomplete["requirements"] = true
			continue
		}
		seen[id]++
		r.requirement(consumer, id, seen[id], r.source(pkg, param.Pos()))
	}
}

func (r *reader) requirement(consumer, port string, ordinal int, source row) {
	_, suffix, _ := strings.Cut(consumer, ":")
	name := port[strings.LastIndex(port, "/")+1:]
	id := "requirement:" + suffix + "/" + name
	// A route, tool and provider may share the same semantic suffix.
	if strings.HasPrefix(consumer, "route:") || strings.HasPrefix(consumer, "tool:") {
		host, _, _ := strings.Cut(consumer, ":")
		id = "requirement:" + suffix + "/" + host + "/" + name
	}
	if ordinal > 1 {
		id += "/" + strconv.Itoa(ordinal)
	}
	entity := row{"id": id, "consumerId": consumer, "portId": port, "evidence": "native"}
	setSource(entity, source)
	r.rows["requirements"] = append(r.rows["requirements"], entity)
	target, bound := r.targets[port]
	switch {
	case bound && target != "":
		r.rows["bindings"] = append(r.rows["bindings"], row{"requirementId": id, "targetId": target})
	case !bound:
		owner := r.ports[port]["moduleId"].(string)
		if r.modules[owner]["evidence"] == "inferred" {
			r.incomplete["bindings"] = true
			return
		}
		r.diagnostic("GRT202", "error", fmt.Sprintf("no provider binds %s", port), id, source)
	}
}

func (r *reader) checkCycles() {
	graph := make(map[string][]string)
	consumers := make(map[string]string)
	for _, requirement := range r.rows["requirements"] {
		consumers[requirement["id"].(string)] = requirement["consumerId"].(string)
	}
	for _, binding := range r.rows["bindings"] {
		source := consumers[binding["requirementId"].(string)]
		graph[source] = append(graph[source], binding["targetId"].(string))
	}
	for _, family := range r.rows["families"] {
		id := family["id"].(string)
		for _, candidate := range family["candidates"].([]row) {
			graph[id] = append(graph[id], candidate["providerId"].(string))
		}
	}
	var nodes []string
	for id := range graph {
		nodes = append(nodes, id)
	}
	slices.Sort(nodes)
	state := make(map[string]int)
	var chain []string
	var visit func(string)
	visit = func(id string) {
		if state[id] == 2 {
			return
		}
		if state[id] == 1 {
			start := slices.Index(chain, id)
			r.rows["diagnostics"] = append(r.rows["diagnostics"], row{
				"rule": "GRT204", "severity": "error", "message": "provider dependency cycle",
				"entityId": id, "chain": slices.Clone(chain[start:]),
			})
			return
		}
		state[id] = 1
		chain = append(chain, id)
		slices.Sort(graph[id])
		for _, next := range slices.Compact(graph[id]) {
			visit(next)
		}
		chain = chain[:len(chain)-1]
		state[id] = 2
	}
	for _, id := range nodes {
		visit(id)
	}
}
