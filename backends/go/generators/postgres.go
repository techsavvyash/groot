package scaffold

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/ast"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/techsavvyash/groot/internal/filetree"
	layout "github.com/techsavvyash/groot/internal/project"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

const pgxModule = "github.com/jackc/pgx/v5"
const pgxVersion = "v5.10.0"

func (g generation) postgresDependencies() ([]filetree.Change, error) {
	current, err := filetree.Read(g.root, "go.mod")
	if err != nil {
		return nil, err
	}
	mod, err := modfile.Parse("go.mod", current.Data, nil)
	if err != nil {
		return nil, err
	}
	for _, require := range mod.Require {
		if require.Mod.Path == pgxModule && semver.Compare(require.Mod.Version, pgxVersion) >= 0 && !require.Indirect {
			return nil, nil
		}
	}
	workspace, err := layout.NewStage(g.root.Name(), "postgres-module-")
	if err != nil {
		return nil, err
	}
	defer workspace.Close()
	temp := workspace.Dir
	goMod := fmt.Sprintf("module example.invalid/groot-postgres-dependencies\n\ngo 1.25.0\n\nrequire %s %s\n", pgxModule, pgxVersion)
	if err := os.WriteFile(filepath.Join(temp, "go.mod"), []byte(goMod), 0600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(temp, "driver.go"), []byte("package driver\nimport _ "+fmt.Sprintf("%q", pgxModule+"/stdlib")+"\n"), 0600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	cmd.Dir = temp
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("resolve optional PostgreSQL driver dependencies: %w", err)
	}
	resolved, err := os.ReadFile(filepath.Join(temp, "go.mod"))
	if err != nil {
		return nil, err
	}
	driverMod, err := modfile.Parse("go.mod", resolved, nil)
	if err != nil {
		return nil, err
	}
	existing := make(map[string]*modfile.Require, len(mod.Require))
	for _, require := range mod.Require {
		existing[require.Mod.Path] = require
	}
	for _, require := range driverMod.Require {
		prior := existing[require.Mod.Path]
		version, indirect := require.Mod.Version, require.Indirect
		if prior != nil {
			if semver.Compare(prior.Mod.Version, version) > 0 {
				version = prior.Mod.Version
			}
			indirect = prior.Indirect && indirect
			if prior.Mod.Version == version && prior.Indirect == indirect {
				continue
			}
			if err := mod.DropRequire(prior.Mod.Path); err != nil {
				return nil, err
			}
		}
		mod.AddNewRequire(require.Mod.Path, version, indirect)
	}
	mod.Cleanup()
	updated, err := mod.Format()
	if err != nil {
		return nil, err
	}
	sum, err := filetree.Read(g.root, "go.sum")
	if err != nil {
		return nil, err
	}
	driverSums, err := os.ReadFile(filepath.Join(temp, "go.sum"))
	if err != nil {
		return nil, err
	}
	union := map[string]bool{}
	for _, source := range [][]byte{sum.Data, driverSums} {
		for line := range strings.SplitSeq(string(source), "\n") {
			if line != "" {
				union[line] = true
			}
		}
	}
	sums := strings.Join(slices.Sorted(maps.Keys(union)), "\n") + "\n"
	// Resolve the driver against the consuming module's selected graph. Other
	// dependencies can already select newer transitive versions than pgx does
	// in isolation.
	probe, err := modfile.Parse("go.mod", updated, nil)
	if err != nil {
		return nil, err
	}
	replacements := slices.Clone(probe.Replace)
	for _, replacement := range replacements {
		if replacement.New.Version != "" || filepath.IsAbs(replacement.New.Path) {
			continue
		}
		absolute, err := filepath.Abs(filepath.Join(g.dir, replacement.New.Path))
		if err != nil {
			return nil, err
		}
		if err := probe.AddReplace(replacement.Old.Path, replacement.Old.Version, absolute, ""); err != nil {
			return nil, err
		}
	}
	probeMod, err := probe.Format()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(temp, "go.mod"), probeMod, 0600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(temp, "go.sum"), []byte(sums), 0600); err != nil {
		return nil, err
	}
	graph := exec.CommandContext(ctx, "go", "list", "-deps", "-mod=mod", "./...")
	graph.Dir, graph.Env = temp, cmd.Env
	if err := graph.Run(); err != nil {
		return nil, fmt.Errorf("resolve PostgreSQL dependencies in the project module: %w", err)
	}
	graphMod, err := os.ReadFile(filepath.Join(temp, "go.mod"))
	if err != nil {
		return nil, err
	}
	selected, err := modfile.Parse("go.mod", graphMod, nil)
	if err != nil {
		return nil, err
	}
	metadata := exec.CommandContext(ctx, "go", "list", "-mod=mod", "-m", "-json", "all")
	metadata.Dir, metadata.Env = temp, cmd.Env
	data, err := metadata.Output()
	if err != nil {
		return nil, fmt.Errorf("read selected PostgreSQL module versions: %w", err)
	}
	versions := map[string]string{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	for decoder.More() {
		var module struct{ Path, Version string }
		if err := decoder.Decode(&module); err != nil {
			return nil, err
		}
		versions[module.Path] = module.Version
	}
	var download []string
	requirements := make([]*modfile.Require, 0, len(mod.Require))
	required := make(map[string]bool)
	for _, require := range append(slices.Clone(mod.Require), selected.Require...) {
		if required[require.Mod.Path] {
			continue
		}
		required[require.Mod.Path] = true
		next := *require
		if version := versions[next.Mod.Path]; version != "" && version != next.Mod.Version {
			next.Mod.Version = version
			download = append(download, next.Mod.Path+"@"+version)
		}
		if next.Mod.Path == "github.com/goforj/wire" {
			if _, err := os.Stat(filepath.Join(g.dir, "cmd", "service", "wire.go")); err == nil {
				next.Indirect = false
			}
		}
		requirements = append(requirements, &next)
	}
	mod.SetRequire(requirements)
	if len(download) > 0 {
		fetch := exec.CommandContext(ctx, "go", append([]string{"mod", "download"}, download...)...)
		fetch.Dir, fetch.Env = temp, cmd.Env
		if err := fetch.Run(); err != nil {
			return nil, fmt.Errorf("record PostgreSQL dependency checksums: %w", err)
		}
	}

	// Keep the consuming module's original local replacement paths and
	// direct/indirect flags. Only selected versions and sums were resolved.
	updated, err = mod.Format()
	if err != nil {
		return nil, err
	}
	finalSum, err := os.ReadFile(filepath.Join(temp, "go.sum"))
	if err != nil {
		return nil, err
	}
	sums = string(finalSum)

	sumMode := sum.Mode
	if sumMode == 0 {
		sumMode = 0644
	}
	return []filetree.Change{
		{Path: "go.mod", Old: current, New: filetree.ExistingFile(updated, current.Mode)},
		{Path: "go.sum", Old: sum, New: filetree.ExistingFile([]byte(sums), sumMode)},
	}, nil
}

func postgresTable(feature, name string) string {
	table := strings.ReplaceAll(feature+"_"+name+"_entries", "-", "_")
	if len(table) > 63 {
		digest := sha256.Sum256([]byte(table))
		table = fmt.Sprintf("%s_%x", table[:50], digest[:6])
	}
	return table
}

func postgresFiles(pkg, symbol, feature, name string, contract outboundContract, required bool) ([]source, error) {
	cfgOption := ""
	if required {
		cfgOption = ",c.Required()"
	}
	adapter := fmt.Sprintf(`package %s

import (
 "context"
 "database/sql"
 "errors"
 "time"
 outbound %q
 c %q
 _ %q
)

%s

var DSN = c.Secret(%q%s)
var Config = c.Group(%q,DSN)

type %s struct{db *sql.DB}

func New%s(snapshot c.Snapshot)(*%s,func(),error){
 url:=DSN.Get(snapshot)
 if url==""{return nil,nil,errors.New("configured PostgreSQL credential is missing")}
 db,err:=sql.Open("pgx",url)
 if err!=nil{return nil,nil,errors.New("invalid PostgreSQL connection configuration")}
 db.SetMaxOpenConns(8)
 ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second)
 defer cancel()
 if err:=db.PingContext(ctx);err!=nil{
  _=db.Close()
  return nil,nil,errors.New("configured PostgreSQL is unavailable")
 }
 return &%s{db:db},func(){_=db.Close()},nil
}
`, pkg, contract.pkg, runtimeModule+"/config", pgxModule+"/stdlib", adapterAssertions(symbol, contract.names),
		name+".dsn", cfgOption, feature, symbol, symbol, symbol, symbol)
	files := []source{}
	if isMemoryContract(contract.contract) {
		table := postgresTable(feature, name)
		check := fmt.Sprintf("rows,err:=db.QueryContext(ctx,%q)\n if err!=nil{_=db.Close();return nil,nil,errors.New(\"apply the adapter's database migration before startup\")}\n _=rows.Close()\n ", "SELECT store_key,store_value FROM "+table+" WHERE false")
		adapter = strings.Replace(adapter, "return &"+symbol+"{db:db}", check+"return &"+symbol+"{db:db}", 1)

		adapter += fmt.Sprintf(`
func (a *%s) Save(ctx context.Context,key,value string)error{
 _,err:=a.db.ExecContext(ctx,%cINSERT INTO %s(store_key,store_value) VALUES($1,$2)
 ON CONFLICT(store_key) DO UPDATE SET store_value=EXCLUDED.store_value%c,key,value)
 return err
}

func (a *%s) Load(ctx context.Context,key string)(string,bool,error){
 var value string
 err:=a.db.QueryRowContext(ctx,%cSELECT store_value FROM %s WHERE store_key=$1%c,key).Scan(&value)
 if errors.Is(err,sql.ErrNoRows){return "",false,nil}
 return value,err==nil,err
}
`, symbol, 96, table, 96, symbol, 96, table, 96)
		files = append(files, source{"001_" + table + ".sql", fmt.Sprintf("CREATE TABLE %s (\n    store_key text PRIMARY KEY,\n    store_value text NOT NULL\n);\n", table)})
	} else {
		source := scaffoldAdapter(pkg, symbol, contract)
		_, parsed, err := parseSource([]byte(source))
		if err != nil {
			return nil, err
		}
		foreign := make(map[string]string)
		for path, alias := range declaredImports(parsed) {
			if path != contract.pkg && path != "errors" {
				foreign[path] = alias
			}
		}
		data, aliases, err := ensureImports([]byte(adapter), foreign)
		if err != nil {
			return nil, err
		}
		for path, original := range foreign {
			if aliases[path] != original {
				return nil, fmt.Errorf("custom contract import %s conflicts with a PostgreSQL adapter dependency", path)
			}
		}
		start := strings.Index(source, "func (*"+symbol+")")
		if start >= 0 {
			adapter = string(data) + "\n// Implement each application-specific operation using the configured database.\n" + source[start:]
		}
	}
	return append(files, source{name + ".go", adapter}), nil
}

func (g generation) bindPostgresConfig(feature, name, constructorPath string) (filetree.Change, error) {
	base := featureDir(feature)
	path := filepath.Join(base, "config.go")
	image, err := filetree.Read(g.root, path)
	if err != nil {
		return filetree.Change{}, err
	}
	alias := "out" + title(name)
	if !image.Exists() {
		pkg, err := g.packageName(base, "feature")
		if err != nil {
			return filetree.Change{}, err
		}
		declarations := fmt.Sprintf("package %s\nimport (c %q; %s %q)\nvar Config=c.Group(%q,%s.DSN)\n", pkg, runtimeModule+"/config", alias, constructorPath, feature, alias)
		files, err := g.createFiles(base, []source{{"config.go", declarations}})
		if err != nil {
			return filetree.Change{}, err
		}
		return files[0], nil
	}
	data, aliases, err := ensureImports(image.Data, map[string]string{constructorPath: alias})
	if err != nil {
		return filetree.Change{}, err
	}
	set, file, err := parseSource(data)
	if err != nil {
		return filetree.Change{}, err
	}
	expr, ok := namedValue(file, "Config")
	if !ok {
		return filetree.Change{}, fmt.Errorf("%s: add the PostgreSQL DSN to the module's Config group", path)
	}
	group, ok := expr.(*ast.CallExpr)
	if !ok || !selectorOf(group.Fun, aliases[runtimeModule+"/config"], "Group") {
		return filetree.Change{}, fmt.Errorf("%s: add the PostgreSQL DSN to the static Config group", path)
	}
	return filetree.Change{Path: path, Old: image, New: filetree.ExistingFile(appendCallArg(data, set, group, aliases[constructorPath]+".DSN"), image.Mode)}, nil
}
