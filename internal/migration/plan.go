// Package migration plans and applies application-owned PostgreSQL migrations.
package migration

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
)

type Migration struct {
	ID          string `json:"id"`
	File        string `json:"file"`
	SHA256      string `json:"sha256"`
	Destructive bool   `json:"requiresDestructiveReview"`
	stream      string
	number      uint64
	sql         string
}

type Plan struct {
	Version    int         `json:"version"`
	Project    string      `json:"project"`
	Schema     string      `json:"schema,omitempty"`
	ID         string      `json:"id"`
	Migrations []Migration `json:"migrations"`
}

var migrationName = regexp.MustCompile(`^([0-9]{3,})_[a-z0-9][a-z0-9_-]*\.sql$`)
var adapterMigration = regexp.MustCompile(`^(?:internal|src/modules)/[a-z][a-z0-9-]*/adapters/outbound/[a-z][a-z0-9-]*/[^/]+\.sql$`)
var schemaName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

const maximumScript = 4 * 1024 * 1024

func Build(root *os.Root, project, language, schema string) (Plan, error) {
	plan := Plan{Version: 1, Project: project, Schema: schema, Migrations: []Migration{}}
	if schema != "" && !allowedSchema(schema) {
		return plan, errors.New("invalid PostgreSQL migration schema")
	}
	bases := []string{"migrations"}
	if language == "go" {
		bases = append(bases, "internal")
	} else {
		bases = append(bases, "src/modules")
	}
	for _, base := range bases {
		if err := filetree.CheckDirectory(root, filepath.FromSlash(base)); err != nil {
			return plan, err
		}
		err := fs.WalkDir(root.FS(), base, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if path != base && base == "migrations" {
					return fs.SkipDir
				}
				if strings.HasPrefix(entry.Name(), ".") {
					return fs.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".sql") || base != "migrations" && !adapterMigration.MatchString(path) {
				return nil
			}
			match := migrationName.FindStringSubmatch(entry.Name())
			if len(match) == 0 {
				return fmt.Errorf("migration filename needs a three-digit or longer prefix: %s", path)
			}
			number, err := strconv.ParseUint(match[1], 10, 64)
			if err != nil || number == 0 {
				return fmt.Errorf("invalid migration number: %s", path)
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if info.Size() > maximumScript {
				return fmt.Errorf("migration exceeds size limit: %s", path)
			}
			file, err := filetree.Read(root, filepath.FromSlash(path))
			if err != nil {
				return err
			}
			if !file.Exists() || len(file.Data) > maximumScript {
				return fmt.Errorf("migration unavailable: %s", path)
			}
			if strings.Contains(strings.ToLower(string(file.Data)), ledger) {
				return fmt.Errorf("migration %s references the reserved migration history table", path)
			}
			destructive, err := classifySQL(string(file.Data))
			if err != nil {
				return fmt.Errorf("migration %s: %w", path, err)
			}
			checksum := sha256.Sum256(file.Data)
			plan.Migrations = append(plan.Migrations, Migration{
				ID: strings.TrimSuffix(path, ".sql"), File: path, SHA256: hex.EncodeToString(checksum[:]),
				Destructive: destructive, stream: filepath.ToSlash(filepath.Dir(path)), number: number, sql: string(file.Data),
			})
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return plan, err
		}
	}
	slices.SortFunc(plan.Migrations, func(a, b Migration) int {
		if a.number < b.number {
			return -1
		}
		if a.number > b.number {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	seen := map[string]map[uint64]bool{}
	for _, migration := range plan.Migrations {
		if seen[migration.stream] == nil {
			seen[migration.stream] = map[uint64]bool{}
		}
		if seen[migration.stream][migration.number] {
			return plan, fmt.Errorf("duplicate migration number in %s", migration.stream)
		}
		seen[migration.stream][migration.number] = true
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return plan, err
	}
	checksum := sha256.Sum256(data)
	plan.ID = hex.EncodeToString(checksum[:])
	return plan, nil
}

func allowedSchema(schema string) bool {
	return schemaName.MatchString(schema) && !strings.HasPrefix(strings.ToLower(schema), "pg_") && strings.ToLower(schema) != "information_schema"
}
