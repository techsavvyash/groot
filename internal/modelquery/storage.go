package modelquery

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
)

// CheckStorage validates authored logical contracts against their physical
// implementations and verifies migration files and their declared checksums.
func CheckStorage(dir string, model Record, selected ...string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	index := Build(model)
	stores := Rows(model, "storage")
	if len(stores) == 0 && slices.Contains(stringList(model, "incomplete"), "storage") {
		return fmt.Errorf("cannot verify storage: inventory is incomplete and no storage contracts are declared")
	}
	for _, id := range selected {
		if !slices.ContainsFunc(stores, func(store Record) bool { return Text(store, "id") == id }) {
			return fmt.Errorf("unknown storage identifier %s", id)
		}
	}
	for _, storage := range stores {
		if len(selected) > 0 && !slices.Contains(selected, Text(storage, "id")) {
			continue
		}
		if err := checkStorage(root, storage, index.Items); err != nil {
			return fmt.Errorf("%s: %w", Text(storage, "id"), err)
		}
	}
	return nil
}

func checkStorage(root *os.Root, storage Record, items map[string]Record) error {
	port := Text(storage, "portId")
	if Text(items[port], "direction") != "outbound" || Text(items[port], "moduleId") != Text(storage, "moduleId") {
		return fmt.Errorf("logical storage requires an owned outbound port")
	}
	logical := items[Text(storage, "recordTypeId")]
	if logical != nil {
		if Text(logical, "space") != "domain" {
			return fmt.Errorf("logical storage must refer to a domain type")
		}
		for _, field := range append(stringList(storage, "key"), stringList(storage, "scope")...) {
			if keyed(Rows(logical, "fields"), "name")[field] == nil {
				return fmt.Errorf("unknown logical record field %s", field)
			}
		}
	}
	for _, id := range stringList(storage, "atomicWith") {
		kind, _, _ := strings.Cut(id, ":")
		if id == Text(storage, "id") || items[id] == nil || !slices.Contains([]string{"storage", "operation", "event"}, kind) {
			return fmt.Errorf("invalid atomic storage reference %s", id)
		}
	}
	seen := map[string]bool{}
	for _, implementation := range Rows(storage, "implementations") {
		id := Text(implementation, "providerId")
		if seen[id] || !slices.Contains(stringList(items[id], "portIds"), port) {
			return fmt.Errorf("invalid or duplicate implementation %s", id)
		}
		seen[id] = true
		physical := items[Text(implementation, "recordTypeId")]
		if physical != nil && Text(physical, "space") != "storage" {
			return fmt.Errorf("%s physical record must refer to a storage type", id)
		}
		names := map[string]bool{}
		for _, index := range Rows(implementation, "indexes") {
			name := Text(index, "name")
			if names[name] || physical == nil {
				return fmt.Errorf("invalid or duplicate index %s on %s", name, id)
			}
			names[name] = true
			columns := keyed(Rows(physical, "fields"), "name")
			for _, field := range stringList(index, "fields") {
				if columns[field] == nil {
					return fmt.Errorf("index %s refers to unknown column %s", name, field)
				}
			}
		}
		if err := checkMigrations(root, Rows(implementation, "migrations")); err != nil {
			return err
		}
	}
	return nil
}

func checkMigrations(root *os.Root, migrations []Record) error {
	seen := map[string]bool{}
	for _, migration := range migrations {
		id := Text(migration, "id")
		if seen[id] {
			return fmt.Errorf("duplicate migration %s", id)
		}
		for _, parent := range stringList(migration, "dependsOn") {
			if !seen[parent] {
				return fmt.Errorf("migration %s depends on absent or later migration %s", id, parent)
			}
		}
		seen[id] = true
		source, _ := migration["source"].(Record)
		path := filepath.FromSlash(Text(source, "file"))
		file, err := filetree.Read(root, path)
		if err != nil {
			return err
		}
		if !file.Exists() {
			return fmt.Errorf("missing migration source %s", path)
		}
		if expected := Text(migration, "checksum"); expected != "" {
			hash := sha256.Sum256(file.Data)
			if hex.EncodeToString(hash[:]) != expected {
				return fmt.Errorf("migration checksum differs for %s", id)
			}
		}
	}
	return nil
}

func stringList(record Record, key string) []string {
	var values []string
	if list, ok := record[key].([]any); ok {
		for _, item := range list {
			if value, ok := item.(string); ok {
				values = append(values, value)
			}
		}
	}
	return values
}
