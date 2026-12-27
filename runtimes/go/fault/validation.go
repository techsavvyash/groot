package fault

import (
	"regexp"
	"slices"
)

// FieldIssue is the public description of an invalid request field.
type FieldIssue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

const fieldNamePattern = `[A-Za-z_][A-Za-z0-9_-]*`
const indexPattern = `\[(?:0|[1-9][0-9]{0,8})\]`

var (
	fieldName = regexp.MustCompile(`^` + fieldNamePattern + `$`)
	fieldPath = regexp.MustCompile(`^(?:` + fieldNamePattern + `(?:` + indexPattern + `)*|(?:` + indexPattern + `)+)(?:\.` + fieldNamePattern + `(?:` + indexPattern + `)*)*$`)
)

// ValidFieldName reports whether a declared property name can be used as one
// segment of a public validation path.
func ValidFieldName(name string) bool { return len(name) <= 160 && fieldName.MatchString(name) }

// ValidFieldPath accepts bounded property and array paths. Callers must derive
// the property names from a declared input schema.
func ValidFieldPath(path string) bool { return len(path) <= 160 && fieldPath.MatchString(path) }

// FieldIssues gives known field paths a neutral, stable message.
func FieldIssues(paths []string) []FieldIssue {
	paths = slices.Clone(paths)
	slices.Sort(paths)
	paths = slices.Compact(paths)
	var fields []FieldIssue
	for _, path := range paths {
		if ValidFieldPath(path) {
			fields = append(fields, FieldIssue{Path: path, Message: "Invalid value"})
		}
		if len(fields) == 32 {
			break
		}
	}
	return fields
}
