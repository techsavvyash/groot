package cli

import (
	"errors"
	"fmt"
	"strings"
)

type guidance struct {
	Rule        string `json:"rule"`
	Title       string `json:"title"`
	Remediation string `json:"remediation"`
}

var ruleGuidance = map[string][2]string{
	"GRT100": {"Native source could not be checked", "Run the native typechecker and fix missing dependencies or invalid source."},
	"GRT101": {"Disallowed layer dependency", "Keep domain and application code independent of transport and infrastructure. Define a port and inject a matching adapter."},
	"GRT102": {"Undeclared or private cross-module dependency", "Export the required capability from its owner and declare the importing module explicitly."},
	"GRT103": {"Unmanaged Effect execution", "Return the Effect to the owning service or host so cancellation, scope and failures remain managed."},
	"GRT104": {"Cyclic module imports", "Remove the dependency cycle by moving its shared contract into an independent module."},
	"GRT105": {"Dynamic import cannot be checked", "Use a static import with a literal module path."},
	"GRT201": {"Stale or edited generated wiring", "Run groot wire after changing declarations. Restore manually edited generated files from version control before regenerating."},
	"GRT202": {"Missing provider binding", "Declare one provider or provider family that implements the requested port."},
	"GRT203": {"Ambiguous provider binding", "Keep a single active binding for each port, or group alternatives into one provider family."},
	"GRT204": {"Provider dependency cycle", "Use the reported chain to remove a circular dependency or split shared logic behind a narrower port."},
	"GRT301": {"Invalid operation or authored model", "Use a unique operation identifier and correct invalid or conflicting authored IR declarations."},
	"GRT302": {"Duplicate HTTP registration", "Give each registration a distinct method and route path."},
	"GRT303": {"Duplicate MCP registration", "Give each tool a unique public name."},
	"GRT304": {"Unlisted transport registration", "Add the native handler to its module's transport registration list or remove the unused handler."},
	"GRT305": {"Incomplete protected operation authorization", "Declare a canonical operation ID and an inline groot.dev/uses list for composed operations."},
	"GRT306": {"Reserved HTTP path", "Choose a path outside /healthz, /readyz, /docs, /openapi.json and /mcp, including their subpaths."},
	"GRT307": {"Invalid Heimdall operation permissions", "Declare the Heimdall policy in bootstrap, run groot wire and verify the reviewed permission map with groot access heimdall --check FILE."},
	"GRT401": {"Stale or unsupported transport contract", "Fix declarations and run groot contracts export. Commit the refreshed documents when tracking them."},
	"GRT402": {"Unresolved transport expression", "Express the registration using literals and declared non-sensitive startup configuration keys."},
	"GRT403": {"Duplicate transport registration", "Remove the competing registration or assign it a distinct route or tool name."},
	"GRT404": {"Invalid fault catalog declaration", "Declare a static module-owned fault code, category and safe public message."},
	"GRT501": {"Invalid or duplicate fault catalog entry", "Use a unique module code and bind one named error sentinel to a safe public failure."},
	"GRT502": {"Public error missing from the catalog", "Bind the exported error sentinel in the owning module's fault catalog."},
	"GRT503": {"Operation declares an unknown failure", "Reference a sentinel registered in a module fault catalog."},
	"GRT504": {"HTTP failure is missing from the operation contract", "Declare the mapped status in the operation's HTTP error responses."},
}

func explainRule(args []string) error {
	asJSON := false
	rule := ""
	for _, arg := range args {
		if arg == "--json" {
			asJSON = true
			continue
		}
		if rule != "" || strings.HasPrefix(arg, "-") {
			return errors.New(usage)
		}
		rule = strings.ToUpper(arg)
	}
	entry, ok := ruleGuidance[rule]
	if !ok {
		return errors.New("unknown Groot diagnostic rule")
	}
	record := guidance{Rule: rule, Title: entry[0], Remediation: entry[1]}
	if asJSON {
		return writeConfigJSON(record)
	}
	fmt.Printf("%s %s\n%s\n", record.Rule, record.Title, record.Remediation)
	return nil
}
