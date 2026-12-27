package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/planning"
)

func (runner *planRunner) ValidateIntent(dir string, steps []planning.Step) (string, error) {
	// Run in a child to preserve the staging working directory and Go workspace.
	// The stage is private to this plan. Reuse the native model only if no
	// generator has run, and always re-check every requested declaration.
	output := runner.pristineIR
	if steps == nil || dir != runner.pristineDir || output == nil {
		var err error
		output, err = runner.call(dir, "inspect", "--full")
		if err != nil {
			return "", err
		}
		if steps == nil {
			runner.pristineDir, runner.pristineIR = dir, output
		}
	}
	var model modelquery.Record
	if err := irjson.Decode(output, &model); err != nil {
		return "", err
	}
	index := modelquery.Build(model)
	if steps == nil {
		// Keep only the source model for this plan. File markers alone lose
		// track of declarations moved to handwritten files. We still compare
		// every requested property against the final native model below.
		runner.declared = func(step planning.Step) bool {
			feature, name, _ := strings.Cut(step.Target, "/")
			switch step.Kind {
			case "service":
				provider := findProvider(model, feature, symbol(name), nil)
				return slices.ContainsFunc(recordStrings(provider, "portIds"), func(id string) bool { return strings.HasPrefix(id, "port:"+feature+"/inbound/") })
			case "error":
				return declaredError(model, feature, name) != nil
			case "port":
				return index.Items["port:"+feature+"/"+step.Args[0]+"/"+symbol(name)] != nil
			case "http":
				return index.Items["route:"+step.Target] != nil
			case "mcp":
				return index.Items["tool:"+step.Target] != nil
			}
			return false
		}
	}
	for _, step := range steps {
		if err := runner.validateStep(dir, model, index, step, steps); err != nil {
			return "", fmt.Errorf("conflict for %s %s: %w", step.Kind, step.Target, err)
		}
	}
	hash := sha256.Sum256(output)
	return hex.EncodeToString(hash[:]), nil
}

func declaredError(model modelquery.Record, feature, name string) modelquery.Record {
	for _, item := range modelquery.Rows(model, "errors") {
		if modelquery.Text(item, "code") == feature+"."+strings.ReplaceAll(name, "-", "_") {
			return item
		}
	}
	return nil
}

func (runner planRunner) validateStep(dir string, model modelquery.Record, index modelquery.Index, step planning.Step, steps []planning.Step) error {
	feature, name, _ := strings.Cut(step.Target, "/")
	wantSymbol := symbol(name)
	switch step.Kind {
	case "http", "mcp":
		kind := "route"
		if step.Kind == "mcp" {
			kind = "tool"
		}
		id := kind + ":" + step.Target
		registration := index.Items[id]
		if registration == nil {
			return fmt.Errorf("native %s registration is missing", step.Kind)
		}
		if method := optionValue(step.Args, "--method"); method != "" && method != modelquery.Text(registration, "method") {
			return fmt.Errorf("native HTTP method differs from requested %s", method)
		}
		field := "path"
		if step.Kind == "mcp" {
			field = "name"
		}
		if requested := optionValue(step.Args, "--"+field); requested != "" {
			address, _ := registration[field].(modelquery.Record)
			if modelquery.Text(address, "kind") != "literal" || modelquery.Text(address, "value") != requested {
				return fmt.Errorf("native %s %s differs from requested literal %q", step.Kind, field, requested)
			}
		}
		ports := optionPorts(step.Args, "--uses", "--using", "--ports")
		if len(ports) == 0 {
			ports = []string{wantSymbol}
		}
		want := intentPortIDs(feature, "inbound", ports)
		got := nativeRequirements(model, id)
		if !slices.Equal(want, got) {
			return fmt.Errorf("native ports are %v, requested %v", got, want)
		}
		asked := optionValue(step.Args, "--controller")
		actual, err := runner.controller(dir, feature, name, step.Kind, registration)
		if err != nil {
			return err
		}
		if normalizeSymbol(actual) != normalizeSymbol(asked) {
			return fmt.Errorf("native controller is %q, requested %q", actual, asked)
		}
	case "module":
		if index.Items["module:"+step.Target] == nil {
			return fmt.Errorf("native module declaration is missing")
		}
	case "service", "port":
		direction := "inbound"
		if step.Kind == "port" {
			direction = step.Args[0]
		}
		portID := "port:" + feature + "/" + direction + "/" + wantSymbol
		wantPorts := []string{portID}
		if step.Kind == "service" {
			if explicit := planning.ServicePorts(steps, feature, wantSymbol); len(explicit) > 0 {
				wantPorts = explicit
			}
		}
		for _, id := range wantPorts {
			if index.Items[id] == nil {
				return fmt.Errorf("native port %s is missing", id)
			}
		}
		implementation := optionValue(step.Args, "--implementation")
		if step.Kind == "service" || implementation != "" {
			if implementation == "" {
				implementation = wantSymbol
			}
			provider := findProvider(model, feature, implementation, wantPorts)
			if provider == nil {
				return fmt.Errorf("native implementation %s is missing", implementation)
			}
			if requires := optionPorts(step.Args, "--requires"); len(requires) != 0 {
				want := intentPortIDs(feature, "outbound", requires)
				got := nativeRequirements(model, modelquery.Text(provider, "id"))
				if !slices.Equal(want, got) {
					return fmt.Errorf("native service dependencies are %v, requested %v", got, want)
				}
			}
		}
	case "adapter":
		ports := intentPortIDs(feature, "outbound", optionPorts(step.Args, "--implements"))
		family := optionValue(step.Args, "--family")
		provider := findProvider(model, feature, wantSymbol, ports)
		if family != "" {
			provider = index.Items["provider:"+feature+"/"+family+"/"+name]
		}
		var actual []string
		if runner.language == "typescript" {
			evidence, err := typeScriptAdapterIntent(dir, feature, name, provider)
			if err != nil {
				return err
			}
			actual = evidence.Ports
			if provider != nil {
				if !evidence.Bound {
					return fmt.Errorf("native provider does not import the requested adapter")
				}
				// TypeScript can infer the result of an Effect constructor.
				// The native binding is checked against the port by the compiler.
				// Keep explicit annotations as independent evidence of intent.
				declared := recordStrings(provider, "portIds")
				if len(actual) == 0 {
					actual = declared
				} else if !slices.Equal(actual, declared) {
					return fmt.Errorf("native adapter implements %v but is bound to %v", actual, declared)
				}
			}
			if evidence.Postgres != (optionValue(step.Args, "--driver") == "postgres") {
				return fmt.Errorf("native adapter driver differs from requested driver")
			}
		} else if provider != nil && strings.Contains(modelquery.Text(provider, "constructor"), "/internal/"+feature+"/adapters/outbound/"+name+".") {
			// The declaration reader type-checks the constructor result against
			// the bound interfaces. An additional var _ assertion is optional.
			actual = recordStrings(provider, "portIds")
		} else if len(ports) > 0 || family != "" {
			var err error
			actual, err = goAdapterPorts(dir, feature, name)
			if err != nil {
				return err
			}
		}
		if len(ports) > 0 && !slices.Equal(actual, ports) {
			return fmt.Errorf("native adapter implements %v, requested %v", actual, ports)
		}
		if runner.language == "go" {
			sourcePath := filepath.Join(dir, "internal", feature, "adapters", "outbound", name, name+".go")
			tree, err := parser.ParseFile(token.NewFileSet(), sourcePath, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			postgres := slices.ContainsFunc(tree.Imports, func(item *ast.ImportSpec) bool {
				return strings.Trim(item.Path.Value, `"`) == "github.com/jackc/pgx/v5/stdlib"
			})
			if postgres != (optionValue(step.Args, "--driver") == "postgres") {
				return fmt.Errorf("native adapter driver differs from requested driver")
			}
		}
		if family != "" {
			familyRow := index.Items["family:"+feature+"/"+family]
			if familyRow == nil {
				return fmt.Errorf("native provider family %s is missing", family)
			}
			matched := false
			for _, candidate := range modelquery.Rows(familyRow, "candidates") {
				if modelquery.Text(candidate, "name") == name {
					provider = index.Items[modelquery.Text(candidate, "providerId")]
					matched = provider != nil
				}
			}
			if !matched {
				return fmt.Errorf("native family candidate %s is missing", name)
			}
			familyPorts := recordStrings(familyRow, "portIds")
			if len(ports) > 0 && !slices.Equal(ports, familyPorts) {
				return fmt.Errorf("native family ports differ from requested ports")
			}
			if !slices.Equal(actual, familyPorts) {
				return fmt.Errorf("native candidate implements %v, family requires %v", actual, familyPorts)
			}
			if slices.Contains(step.Args, "--default") {
				key := modelquery.Text(familyRow, "selectorKey")
				if index.Items["config:"+key]["default"] != name {
					return fmt.Errorf("native family default is different")
				}
			}
		} else if slices.Contains(step.Args, "--bind") && provider == nil {
			return fmt.Errorf("native adapter binding is missing")
		}
		if family == "" && !slices.Contains(step.Args, "--bind") && provider != nil {
			return fmt.Errorf("native adapter is bound but the request omitted --bind")
		}
	case "error":
		category := optionValue(step.Args, "--kind")
		item := declaredError(model, feature, name)
		if item == nil {
			return fmt.Errorf("native error declaration is missing")
		}
		if modelquery.Text(item, "category") != category {
			return fmt.Errorf("native error category differs from requested %s", category)
		}
	}
	return nil
}

func nativeRequirements(model modelquery.Record, consumerID string) []string {
	var ports []string
	for _, requirement := range modelquery.Rows(model, "requirements") {
		if modelquery.Text(requirement, "consumerId") == consumerID {
			ports = append(ports, modelquery.Text(requirement, "portId"))
		}
	}
	slices.Sort(ports)
	return ports
}

func (runner planRunner) controller(dir, feature, name, transport string, registration modelquery.Record) (string, error) {
	if runner.language == "typescript" {
		var entries []struct {
			Feature, Name, Controller string
			HTTP, MCP                 bool
		}
		data, err := os.ReadFile(filepath.Join(dir, ".groot.json"))
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(data, &entries); err != nil {
			return "", err
		}
		for _, entry := range entries {
			if entry.Feature == feature && entry.Name == name && (transport == "http" && entry.HTTP || transport == "mcp" && entry.MCP) {
				return entry.Controller, nil
			}
		}
		return "", nil
	}
	source, _ := registration["source"].(modelquery.Record)
	path := filepath.Join(dir, filepath.FromSlash(modelquery.Text(source, "file")))
	fileSet := token.NewFileSet()
	tree, err := parser.ParseFile(fileSet, path, nil, 0)
	if err != nil {
		return "", err
	}
	number, _ := source["line"].(json.Number)
	line, err := number.Int64()
	if err != nil || line < 1 {
		return "", fmt.Errorf("invalid native registration source line")
	}
	for _, item := range tree.Decls {
		if declaration, ok := item.(*ast.FuncDecl); ok && declaration.Body != nil &&
			fileSet.Position(declaration.Pos()).Line <= int(line) && fileSet.Position(declaration.End()).Line >= int(line) {
			if declaration.Recv == nil {
				return "", nil
			}
			receiver := declaration.Recv.List[0].Type
			if pointer, ok := receiver.(*ast.StarExpr); ok {
				receiver = pointer.X
			}
			if identifier, ok := receiver.(*ast.Ident); ok {
				return strings.TrimSuffix(identifier.Name, "Controller"), nil
			}
		}
	}
	return "", fmt.Errorf("native registration controller could not be identified")
}

func optionValue(args []string, key string) string {
	for index, arg := range args {
		if arg == key && index+1 < len(args) {
			return args[index+1]
		}
	}
	return ""
}

func optionPorts(args []string, keys ...string) []string {
	var result []string
	for index, arg := range args {
		if slices.Contains(keys, arg) && index+1 < len(args) {
			result = append(result, strings.Split(args[index+1], ",")...)
		}
	}
	return result
}

func intentPortIDs(feature, direction string, ports []string) []string {
	var ids []string
	for _, port := range ports {
		if strings.HasPrefix(port, "port:") {
			ids = append(ids, port)
			continue
		}
		parts := strings.Split(port, "/")
		switch len(parts) {
		case 3:
			ids = append(ids, "port:"+port)
		case 2:
			ids = append(ids, "port:"+parts[0]+"/"+direction+"/"+symbol(parts[1]))
		default:
			ids = append(ids, "port:"+feature+"/"+direction+"/"+symbol(port))
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func symbol(name string) string {
	var result strings.Builder
	for _, part := range strings.Split(name, "-") {
		if part != "" {
			result.WriteString(strings.ToUpper(part[:1]))
			result.WriteString(part[1:])
		}
	}
	return result.String()
}

func normalizeSymbol(name string) string {
	return strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(name))
}

func recordStrings(row modelquery.Record, key string) []string {
	var out []string
	list, _ := row[key].([]any)
	for _, item := range list {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	slices.Sort(out)
	return out
}

func findProvider(model modelquery.Record, feature, name string, ports []string) modelquery.Record {
	for _, row := range modelquery.Rows(model, "providers") {
		if modelquery.Text(row, "moduleId") != "module:"+feature {
			continue
		}
		id := modelquery.Text(row, "id")
		suffix := id[strings.LastIndex(id, "/")+1:]
		if normalizeSymbol(suffix) != normalizeSymbol(name) && normalizeSymbol(suffix) != normalizeSymbol(name+"Service") {
			continue
		}
		actual := recordStrings(row, "portIds")
		if slices.ContainsFunc(ports, func(p string) bool { return !slices.Contains(actual, p) }) {
			continue
		}
		return row
	}
	return nil
}

func goAdapterPorts(dir, feature, name string) ([]string, error) {
	path := filepath.Join(dir, "internal", feature, "adapters", "outbound", name, name+".go")
	tree, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, err
	}
	aliases := map[string]bool{}
	for _, item := range tree.Imports {
		if !strings.HasSuffix(strings.Trim(item.Path.Value, `"`), "/ports/outbound") {
			continue
		}
		alias := "outbound"
		if item.Name != nil {
			alias = item.Name.Name
		}
		aliases[alias] = true
	}
	var ports []string
	for _, decl := range tree.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.VAR {
			continue
		}
		for _, item := range group.Specs {
			value, ok := item.(*ast.ValueSpec)
			if !ok || len(value.Names) != 1 || value.Names[0].Name != "_" {
				continue
			}
			selector, ok := value.Type.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			qualifier, ok := selector.X.(*ast.Ident)
			if ok && aliases[qualifier.Name] {
				ports = append(ports, "port:"+feature+"/outbound/"+selector.Sel.Name)
			}
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}

type adapterIntent struct {
	Ports    []string `json:"ports"`
	Postgres bool     `json:"postgres"`
	Bound    bool     `json:"bound"`
}

func typeScriptAdapterIntent(dir, feature, name string, provider modelquery.Record) (adapterIntent, error) {
	var adapter adapterIntent
	root, err := typeScriptFramework("")
	if err != nil {
		return adapter, err
	}
	source, _ := provider["source"].(modelquery.Record)
	output, err := exec.Command("node", typeScriptScript(root, "adapter-intent"), dir, feature, name, modelquery.Text(source, "file"), modelquery.Text(provider, "constructor")).Output()
	if err != nil {
		if native, ok := err.(*exec.ExitError); ok {
			return adapter, fmt.Errorf("inspect TypeScript adapter: %s", strings.TrimSpace(string(native.Stderr)))
		}
		return adapter, err
	}
	if err := json.Unmarshal(output, &adapter); err != nil {
		return adapter, fmt.Errorf("invalid TypeScript adapter evidence: %w", err)
	}
	return adapter, nil
}
