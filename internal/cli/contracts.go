package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	gocontracts "github.com/techsavvyash/groot/backends/go/contracts"
	"github.com/techsavvyash/groot/internal/backendprotocol"
	"github.com/techsavvyash/groot/internal/delivery"
	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/heimdallmap"
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
)

const contractOpenAPI = "openapi.json"
const contractTools = "mcp.json"

type typeScriptContracts struct {
	OpenAPI json.RawMessage `json:"openapi"`
	Tools   json.RawMessage `json:"tools"`
}

func contractDocuments(manifest project.Manifest, root string) (delivery.Contracts, error) {
	return contractDocumentsForEnvironment(manifest, root, "")
}
func contractDocumentsForEnvironment(manifest project.Manifest, root, environment string) (delivery.Contracts, error) {
	var openapi, tools json.RawMessage
	if manifest.Language == "typescript" {
		if _, err := heimdallmap.Read(root, manifest.Language); err != nil {
			return nil, err
		}
		framework, err := typeScriptFramework("")
		if err != nil {
			return nil, err
		}
		data, err := backendprotocol.ContractsForEnvironment(framework, root, environment)
		if err != nil {
			return nil, err
		}
		var native typeScriptContracts
		if err := irjson.Decode(data, &native); err != nil {
			return nil, errors.New("invalid TypeScript contract export")
		}
		openapi, tools = native.OpenAPI, native.Tools
	} else {
		var err error
		openapi, tools, err = gocontracts.ExportForEnvironment(root, environment)
		if err != nil {
			return nil, err
		}
	}
	return encodeContracts(openapi, tools)
}

func encodeContracts(openapi, tools json.RawMessage) (delivery.Contracts, error) {
	contracts := delivery.Contracts{}
	for _, document := range []struct {
		name string
		raw  json.RawMessage
	}{{contractOpenAPI, openapi}, {contractTools, tools}} {
		var value map[string]any
		if err := irjson.Decode(document.raw, &value); err != nil || value == nil {
			return nil, fmt.Errorf("invalid %s contract projection", document.name)
		}
		if document.name == contractOpenAPI {
			if version, ok := value["openapi"].(string); !ok || !strings.HasPrefix(version, "3.") {
				return nil, errors.New("native backend did not return OpenAPI 3")
			}
			if _, ok := value["paths"].(map[string]any); !ok {
				return nil, errors.New("native OpenAPI is missing paths")
			}
		} else if _, ok := value["tools"].([]any); !ok {
			return nil, errors.New("native MCP discovery is missing tools")
		}
		valueBytes, err := delivery.Pretty(value)
		if err != nil {
			return nil, err
		}
		contracts[document.name] = valueBytes
	}
	return contracts, nil
}

func runContract(command string, args []string) error {
	if command == "mcp" {
		if len(args) == 0 || args[0] != "tools" && args[0] != "export" {
			return errors.New(usage)
		}
		command, args = "tools", args[1:]
	}
	asJSON := false
	var positional []string
	for _, arg := range args {
		if arg == "--json" {
			asJSON = true
		} else {
			positional = append(positional, arg)
		}
	}
	if command == "routes" {
		return listRoutes(positional, asJSON)
	}
	environment := ""
	if command == "openapi" || command == "tools" {
		if len(positional) == 2 && positional[0] == "--env" && positional[1] != "" && !strings.HasPrefix(positional[1], "-") {
			environment = positional[1]
			positional = nil
		}
	}
	if command == "contracts" {
		if len(positional) != 1 || positional[0] != "export" && positional[0] != "check" {
			return errors.New(usage)
		}
	} else if len(positional) != 0 {
		return errors.New(usage)
	}
	manifest, err := project.Load(".")
	if err != nil {
		return err
	}
	contracts, err := contractDocumentsForEnvironment(manifest, ".", environment)
	if err != nil {
		return err
	}
	switch command {
	case "openapi":
		_, err = os.Stdout.Write(contracts[contractOpenAPI])
	case "tools":
		_, err = os.Stdout.Write(contracts[contractTools])
	case "contracts":
		root, err := os.OpenRoot(".")
		if err != nil {
			return err
		}
		defer root.Close()
		if positional[0] == "check" {
			if err := compareContracts(root, contracts); err != nil {
				return err
			}
		} else {
			var changes []filetree.Change
			for _, name := range []string{contractOpenAPI, contractTools} {
				path := filepath.Join("api", name)
				old, err := filetree.Read(root, path)
				if err != nil {
					return err
				}
				changes = append(changes, filetree.Change{Path: path, Old: old, New: filetree.ExistingFile(contracts[name], 0644)})
			}
			if err := filetree.Apply(root, changes); err != nil {
				return err
			}
		}
		if asJSON {
			return writeConfigJSON(map[string]any{"valid": true, "files": []string{"api/openapi.json", "api/mcp.json"}})
		}
		fmt.Println("API contracts are current")
	}
	return err
}

func listRoutes(args []string, asJSON bool) error {
	environment := ""
	if len(args) == 2 && args[0] == "--env" && args[1] != "" && !strings.HasPrefix(args[1], "-") {
		environment = args[1]
	} else if len(args) > 0 {
		return errors.New(usage)
	}
	model, err := fullModel(".")
	if err != nil {
		return err
	}
	if environment != "" {
		report, err := resolveDeployment(environment, model)
		if err != nil {
			return err
		}
		if asJSON {
			return writeConfigJSON(report.Routes)
		}
		for _, route := range report.Routes {
			fmt.Printf("%s %s %s\n", route.Method, route.Path, route.ID)
		}
		return nil
	}
	routes := modelquery.Rows(model, "routes")
	if asJSON {
		return writeConfigJSON(routes)
	}
	for _, route := range routes {
		path := route["path"]
		if expr, ok := path.(modelquery.Record); ok && modelquery.Text(expr, "kind") == "literal" {
			path = expr["value"]
		}
		value, _ := json.Marshal(path)
		fmt.Printf("%s %s %s\n", modelquery.Text(route, "method"), value, modelquery.Text(route, "id"))
	}
	return nil
}

func compareContracts(root *os.Root, expected delivery.Contracts) error {
	for _, name := range []string{contractOpenAPI, contractTools} {
		path := filepath.Join("api", name)
		file, err := filetree.Read(root, path)
		if err != nil {
			return err
		}
		if !file.Exists() || !bytes.Equal(file.Data, expected[name]) {
			return fmt.Errorf("%s is missing or stale; run groot contracts export", path)
		}
	}
	return nil
}

func checkTrackedContracts(manifest project.Manifest) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	tracked, err := hasTrackedContracts(root)
	if err != nil || !tracked {
		return err
	}
	contracts, err := contractDocuments(manifest, ".")
	if err != nil {
		return err
	}
	return compareContracts(root, contracts)
}

func hasTrackedContracts(root *os.Root) (bool, error) {
	tracked := false
	for _, name := range []string{contractOpenAPI, contractTools} {
		file, err := filetree.Read(root, filepath.Join("api", name))
		if err != nil {
			return false, err
		}
		tracked = tracked || file.Exists()
	}
	return tracked, nil
}
