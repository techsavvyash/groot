package scaffold

import (
	"fmt"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
)

type injectorProfile struct {
	name, assembler             string
	profiles                    []string
	params, providers, register strings.Builder
	roots, httpRoots, mcpRoots  []declarations.Port
	explicit, legacy            bool
}

type transportProfiles struct {
	combined, http, mcp, none *injectorProfile
}

func injectorProfiles() transportProfiles {
	profile := func(name, assembler string) *injectorProfile {
		return &injectorProfile{name: name, assembler: assembler, profiles: []string{"groot.Profile" + name}}
	}
	return transportProfiles{
		combined: profile("Combined", "assemble"),
		http:     profile("HTTP", "assembleHTTP"),
		mcp:      profile("MCP", "assembleMCP"),
		none:     profile("None", "assembleNone"),
	}
}

func (t transportProfiles) all() []*injectorProfile {
	return []*injectorProfile{t.combined, t.http, t.mcp, t.none}
}

func (p *injectorProfile) accepts(host string) bool {
	return p.name == "Combined" || p.name == host
}

func (p *injectorProfile) enabled(root declarations.Port) string {
	http, mcp := slices.Contains(p.httpRoots, root), slices.Contains(p.mcpRoots, root)
	switch {
	case http && mcp:
		return "groot.ActiveTransports(cfg)!=groot.ProfileNone"
	case http:
		return "groot.ActiveTransports(cfg)&groot.ProfileHTTP!=0"
	default:
		return "groot.ActiveTransports(cfg)&groot.ProfileMCP!=0"
	}
}

// Declared graphs can share one injector across all transport modes. Legacy
// Wire sets are opaque and need their native reachability boundary.
func (t transportProfiles) planned() []*injectorProfile {
	all, http, mcp := t.combined, t.http, t.mcp
	all.httpRoots, all.mcpRoots = http.roots, mcp.roots
	if all.legacy {
		return compactProfiles(t.all())
	}
	all.register.Reset()
	for _, p := range []*injectorProfile{http, mcp} {
		if p.register.Len() > 0 {
			fmt.Fprintf(&all.register, "if groot.ActiveTransports(cfg)&%s!=0{\n%s}\n", p.profiles[0], p.register.String())
		}
	}
	return []*injectorProfile{all}
}

func compactProfiles(profiles []*injectorProfile) []*injectorProfile {
	var result []*injectorProfile
	for _, candidate := range profiles {
		var equivalent *injectorProfile
		for _, prior := range result {
			if candidate.register.String() == prior.register.String() && candidate.params.String() == prior.params.String() {
				equivalent = prior
				break
			}
		}
		if equivalent != nil {
			equivalent.profiles = append(equivalent.profiles, candidate.profiles...)
		} else {
			result = append(result, candidate)
		}
	}
	return result
}

func unconfiguredBuild(profiles []*injectorProfile, declared bool) string {
	var build strings.Builder
	const signature = "(cfg groot.Config)(*groot.Runtime,func(),error)"
	if len(profiles) == 1 {
		writeInjector(&build, "buildApp", profiles[0], signature, declared)
		return build.String()
	}
	fmt.Fprintln(&build, "func buildApp"+signature+"{\nswitch groot.ActiveTransports(cfg){")
	for _, profile := range profiles {
		fmt.Fprintf(&build, "case %s:return build%s(cfg)\n", strings.Join(profile.profiles, ","), profile.name)
	}
	fmt.Fprintln(&build, "}\n panic(\"unknown Groot transport profile\")\n}")
	for _, profile := range profiles {
		writeInjector(&build, "build"+profile.name, profile, signature, declared)
	}
	return build.String()
}

func writeInjector(out *strings.Builder, name string, profile *injectorProfile, signature string, declared bool) {
	providers := profile.providers.String()
	if declared && (profile.explicit || profile.legacy) {
		providers = "wire.NewSet(" + providers + "declaredProviders),"
	}
	fmt.Fprintf(out, "func %s%s{\nwire.Build(%s%s)\nreturn nil,nil,nil\n}\n", name, signature, providers, profile.assembler)
}

func assembleProfiles(profiles []*injectorProfile, catalogs, annotations string, configured bool) string {
	var result strings.Builder
	for _, profile := range profiles {
		params := profile.params.String()
		if configured {
			params = ", settings grootConfig.Snapshot" + params
		}
		fmt.Fprintf(&result, `func %s(cfg groot.Config%s)(*groot.Runtime,error){
 rt,err:=groot.New(cfg%s)
 if err!=nil{return nil,err}
 %s
 %s
 return rt,nil
 }
 `, profile.assembler, params, catalogs, profile.register.String(), annotations)
	}
	return result.String()
}
