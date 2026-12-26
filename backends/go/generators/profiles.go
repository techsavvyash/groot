package scaffold

import (
	"fmt"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
)

type injectorProfile struct {
	assembler                   string
	profiles                    []string
	params, providers, register strings.Builder
	roots                       []declarations.Port
	explicit, legacy            bool
}

func injectorProfiles() []*injectorProfile {
	return []*injectorProfile{
		{assembler: "assemble", profiles: []string{"groot.ProfileCombined"}},
		{assembler: "assembleHTTP", profiles: []string{"groot.ProfileHTTP"}},
		{assembler: "assembleMCP", profiles: []string{"groot.ProfileMCP"}},
		{assembler: "assembleNone", profiles: []string{"groot.ProfileNone"}},
	}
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
	for index, profile := range profiles {
		fmt.Fprintf(&build, "case %s:return buildProfile%d(cfg)\n", strings.Join(profile.profiles, ","), index)
	}
	fmt.Fprintln(&build, "}\n panic(\"unknown Groot transport profile\")\n}")
	for index, profile := range profiles {
		writeInjector(&build, fmt.Sprintf("buildProfile%d", index), profile, signature, declared)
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
