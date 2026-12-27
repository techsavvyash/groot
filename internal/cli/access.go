package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"

	gocontracts "github.com/techsavvyash/groot/backends/go/contracts"
	"github.com/techsavvyash/groot/internal/backendprotocol"
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/project"
)

const accessUsage = `Usage:
  groot access heimdall [--json]
  groot access heimdall --check FILE [--json]`

var (
	accessOperationID  = regexp.MustCompile(`^operation:[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)+$`)
	heimdallPermission = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
)

type accessOptions struct {
	file string
	json bool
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
		case "--check":
			i++
			if options.file != "" || i >= len(args) || args[i] == "" || args[i] == "--json" || args[i] == "--check" {
				return options, errors.New(accessUsage)
			}
			options.file = args[i]
		default:
			return options, errors.New(accessUsage)
		}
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
	operations, err := accessOperations(".")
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
		if report.StaleCount > 0 {
			fmt.Printf("Stale permission entries: %d\n", report.StaleCount)
		}
	}
	if !report.Valid {
		return errors.New("Heimdall permission map is invalid")
	}
	return nil
}

func accessOperations(root string) ([]string, error) {
	manifest, err := project.Load(root)
	if err != nil {
		return nil, err
	}
	if manifest.Language == "go" {
		ids, err := gocontracts.AccessOperations(root)
		if err != nil {
			return nil, errors.New("could not recover Go access operations; use explicit native registrations with canonical operation IDs and run groot wire")
		}
		return validateAccessOperations(ids)
	}
	framework, err := typeScriptFramework("")
	if err != nil {
		return nil, err
	}
	data, err := backendprotocol.Call(framework, "access-operations", root)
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

func readHeimdallPermissions(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("could not open Heimdall permission map")
	}
	defer file.Close()
	const limit = 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit {
		return nil, errors.New("could not read Heimdall permission map; maximum size is 1 MiB")
	}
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
}

func compareHeimdallPermissions(operations []string, permissions map[string]string) heimdallPermissionReport {
	report := heimdallPermissionReport{Missing: []string{}, Invalid: []string{}, StaleCount: len(permissions)}
	for _, id := range operations {
		permission, present := permissions[id]
		switch {
		case !present:
			report.Missing = append(report.Missing, id)
		case len(permission) > 128 || !heimdallPermission.MatchString(permission):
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
