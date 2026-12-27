package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	gocontracts "github.com/techsavvyash/groot/backends/go/contracts"
	"github.com/techsavvyash/groot/internal/backendprotocol"
	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/heimdallmap"
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/project"
)

const accessUsage = `Usage:
  groot access heimdall [--json]
  groot access heimdall --check FILE [--manifest FILE] [--json]`

var (
	accessOperationID  = regexp.MustCompile(`^operation:[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)+$`)
	heimdallPermission = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
)

type accessOptions struct {
	file     string
	manifest string
	json     bool
}

func parseAccess(args []string) (accessOptions, error) {
	var options accessOptions
	if len(args) == 0 || args[0] != "heimdall" {
		return options, errors.New(accessUsage)
	}
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--json":
			if options.json {
				return options, errors.New(accessUsage)
			}
			options.json = true
		case "--check", "--manifest":
			target := &options.file
			if args[i] == "--manifest" {
				target = &options.manifest
			}
			i++
			if *target != "" || i >= len(args) || args[i] == "" || strings.HasPrefix(args[i], "--") {
				return options, errors.New(accessUsage)
			}
			*target = args[i]
		default:
			return options, errors.New(accessUsage)
		}
	}
	if options.manifest != "" && options.file == "" {
		return options, errors.New(accessUsage)
	}
	return options, nil
}

func runAccess(args []string) error {
	if slices.Equal(args, []string{"--help"}) || slices.Equal(args, []string{"heimdall", "--help"}) ||
		slices.Equal(args, []string{"-h"}) || slices.Equal(args, []string{"heimdall", "-h"}) {
		fmt.Println(accessUsage)
		return nil
	}
	options, err := parseAccess(args)
	if err != nil {
		return err
	}
	operations, err := accessOperations(".", false)
	if err != nil {
		return err
	}
	if options.file == "" {
		template := make(map[string]string, len(operations))
		for _, operation := range operations {
			template[operation] = ""
		}
		return writeConfigJSON(template)
	}
	permissions, err := readHeimdallPermissions(options.file)
	if err != nil {
		return err
	}
	report := compareHeimdallPermissions(operations, permissions)
	if options.manifest != "" {
		catalog, err := readPermissionCatalog(options.manifest)
		if err != nil {
			return err
		}
		for _, id := range operations {
			if permission, ok := permissions[id]; ok && validPermission(permission) && !catalog[permission] {
				report.Undeclared = append(report.Undeclared, id)
				report.Valid = false
			}
		}
	}
	if options.json {
		if err := writeConfigJSON(report); err != nil {
			return err
		}
	} else if report.Valid {
		fmt.Println("Heimdall permission map is valid")
	} else {
		for _, operation := range report.Missing {
			fmt.Printf("Missing permission for %s\n", operation)
		}
		for _, operation := range report.Invalid {
			fmt.Printf("Invalid Heimdall permission for %s\n", operation)
		}
		for _, operation := range report.Undeclared {
			fmt.Printf("Permission absent from product manifest for %s\n", operation)
		}
		if report.StaleCount > 0 {
			fmt.Printf("Stale permission entries: %d\n", report.StaleCount)
		}
	}
	if !report.Valid {
		return errors.New("Heimdall permission map is invalid")
	}
	return nil
}

func accessOperations(root string, requirePolicy bool) ([]string, error) {
	manifest, err := project.Load(root)
	if err != nil {
		return nil, err
	}
	if manifest.Language == "go" {
		inventory := gocontracts.AccessOperations
		if requirePolicy {
			inventory = gocontracts.HeimdallOperations
		}
		ids, err := inventory(root)
		if err != nil {
			return nil, errors.New("could not recover Go access operations; use explicit native registrations with canonical operation IDs and run groot wire")
		}
		return validateAccessOperations(ids)
	}
	framework, err := typeScriptFramework("")
	if err != nil {
		return nil, err
	}
	capability := "access-operations"
	if requirePolicy {
		capability = "heimdall-operations"
	}
	data, err := backendprotocol.Call(framework, capability, root)
	if err != nil {
		return nil, errors.New("could not recover TypeScript access operations; use a current toolkit and run groot wire")
	}
	return decodeAccessOperations(data)
}

func decodeAccessOperations(data []byte) ([]string, error) {
	var ids []string
	if err := irjson.Decode(data, &ids); err != nil {
		return nil, errors.New("invalid native access operation evidence")
	}
	return validateAccessOperations(ids)
}

func validateAccessOperations(ids []string) ([]string, error) {
	if ids == nil {
		return nil, errors.New("missing native access operation evidence")
	}
	slices.Sort(ids)
	for i, id := range ids {
		if len(id) > 160 || !accessOperationID.MatchString(id) || i > 0 && ids[i-1] == id {
			return nil, errors.New("invalid or duplicate native access operation ID")
		}
	}
	return ids, nil
}

const permissionFileLimit = 1 << 20

func readPermissionDocument(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > permissionFileLimit {
		return nil, errors.New("expected a regular Heimdall JSON file of at most 1 MiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("could not open Heimdall JSON file")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, permissionFileLimit+1))
	if err != nil || len(data) > permissionFileLimit {
		return nil, errors.New("could not read Heimdall JSON file within the 1 MiB limit")
	}
	return data, nil
}

func readHeimdallPermissions(path string) (map[string]string, error) {
	data, err := readPermissionDocument(path)
	if err != nil {
		return nil, err
	}
	return parseHeimdallPermissions(data)
}

func parseHeimdallPermissions(data []byte) (map[string]string, error) {
	var properties map[string]any
	if err := irjson.Decode(data, &properties); err != nil || properties == nil {
		return nil, errors.New("expected one JSON permission map with unique keys and string values")
	}
	permissions := make(map[string]string, len(properties))
	for key, value := range properties {
		permission, ok := value.(string)
		if !ok {
			return nil, errors.New("expected one JSON permission map with unique keys and string values")
		}
		permissions[key] = permission
	}
	return permissions, nil
}

type heimdallPermissionReport struct {
	Valid      bool     `json:"valid"`
	Missing    []string `json:"missing"`
	Invalid    []string `json:"invalid"`
	StaleCount int      `json:"staleCount"`
	Undeclared []string `json:"undeclared,omitempty"`
}

func compareHeimdallPermissions(operations []string, permissions map[string]string) heimdallPermissionReport {
	report := heimdallPermissionReport{Missing: []string{}, Invalid: []string{}, StaleCount: len(permissions)}
	for _, id := range operations {
		permission, present := permissions[id]
		switch {
		case !present:
			report.Missing = append(report.Missing, id)
		case permission != heimdallmap.Public && !validPermission(permission):
			report.Invalid = append(report.Invalid, id)
		}
		if present {
			report.StaleCount--
		}
	}
	slices.Sort(report.Missing)
	slices.Sort(report.Invalid)
	report.Valid = len(report.Missing) == 0 && len(report.Invalid) == 0 && report.StaleCount == 0
	return report
}

func validPermission(permission string) bool {
	return len(permission) <= 128 && heimdallPermission.MatchString(permission)
}

// Check the vocabulary only. Full product validation and deployment binding
// belong to Heimdall. Permission names and unknown input never enter diagnostics.
func readPermissionCatalog(path string) (map[string]bool, error) {
	data, err := readPermissionDocument(path)
	if err != nil {
		return nil, err
	}
	invalid := errors.New("expected a Heimdall v1 product manifest with unique permissions")
	var document map[string]any
	if err := irjson.Decode(data, &document); err != nil || document["schemaVersion"] != json.Number("1") {
		return nil, invalid
	}
	values, ok := document["permissions"].([]any)
	if !ok || len(values) == 0 {
		return nil, invalid
	}
	catalog := make(map[string]bool, len(values))
	for _, value := range values {
		permission, ok := value.(string)
		if !ok || !validPermission(permission) || catalog[permission] {
			return nil, invalid
		}
		catalog[permission] = true
	}
	return catalog, nil
}

func heimdallMapPath(language string) string {
	if language == "go" {
		return "internal/bootstrap/heimdall.permissions.json"
	}
	return "src/bootstrap/heimdall.permissions.json"
}

// A checked-in bootstrap map opts into full coverage. Keep wire independent
// so a developer can regenerate registrations before updating permissions.
func checkStartupInputs(language string, asJSON bool) error {
	if err := checkWiringPresence(language, asJSON); err != nil {
		return err
	}
	path := heimdallMapPath(language)
	if err := checkHeimdallMap(path); err != nil {
		if asJSON {
			if outputErr := writeConfigJSON([]map[string]string{{"rule": "GRT307", "file": path, "remediation": err.Error()}}); outputErr != nil {
				return outputErr
			}
		}
		return fmt.Errorf("GRT307 %s: %w", path, err)
	}
	return nil
}

func checkHeimdallMap(path string) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	transportPath := filepath.Join(filepath.Dir(path), "heimdall.transport.json")
	if err := heimdallmap.CheckTransport(root, transportPath); err != nil {
		return fmt.Errorf("%s: %w", transportPath, err)
	}
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > permissionFileLimit {
		return errors.New("use a regular project permission map of at most 1 MiB")
	}
	file, err := filetree.Read(root, path)
	if err != nil || !file.Exists() || len(file.Data) > permissionFileLimit {
		return errors.New("cannot read the project permission map")
	}
	permissions, err := parseHeimdallPermissions(file.Data)
	if err != nil {
		return err
	}
	operations, err := accessOperations(".", true)
	if err != nil {
		return errors.New("declare the Heimdall policy and run groot wire to verify native operations")
	}
	report := compareHeimdallPermissions(operations, permissions)
	if !report.Valid {
		return fmt.Errorf("run groot access heimdall --check %s to resolve %d missing, %d invalid and %d stale entries", path, len(report.Missing), len(report.Invalid), report.StaleCount)
	}
	return nil
}
