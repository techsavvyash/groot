package migration

import (
	"errors"
	"regexp"
	"slices"
	"strings"
)

func classifySQL(sql string) (bool, error) {
	statements, err := scanStatements(sql)
	if err != nil {
		return false, err
	}
	if len(statements) == 0 {
		return false, errors.New("migration contains no statements")
	}
	review := false
	created := map[string]bool{}
	for _, statement := range statements {
		words := statement.words
		switch words[0] {
		case "BEGIN", "START", "COMMIT", "END", "ROLLBACK", "ABORT", "SAVEPOINT", "RELEASE", "PREPARE",
			"COPY", "VACUUM", "SET", "RESET", "DISCARD":
			return false, errors.New("migration uses a statement incompatible with managed transactions")
		}
		if len(words) > 1 && (words[0] == "CREATE" || words[0] == "DROP" || words[0] == "REINDEX") && slices.Contains(words, "CONCURRENTLY") {
			return false, errors.New("concurrent DDL is incompatible with managed transactions")
		}
		if additive(words) {
			if m := createFreshTable.FindStringSubmatch(statement.sql); m != nil {
				created[strings.ToLower(m[1])] = true
			}
			continue
		}
		if words[0] == "INSERT" {
			if m := seedFreshTable.FindStringSubmatch(statement.sql); m != nil && created[strings.ToLower(m[1])] {
				continue
			}
		}
		review = true
	}
	return review, nil
}

// A table created unconditionally in this migration cannot contain existing
// rows. Recognize only plain, unqualified names and literal VALUES. In
// particular IF NOT EXISTS, casts, calls, upserts and queries need review.
// Matching the original statement is essential: the word scanner discards
// punctuation, quoted identifiers and strings.
const (
	sqlName     = `[a-zA-Z_][a-zA-Z_0-9]{0,62}`
	seedLiteral = `(?:[+-]?[0-9]+(?:\.[0-9]+)?|'(?:[^']|'')*'|(?i:TRUE|FALSE|NULL))`
	seedRow     = `\(\s*` + seedLiteral + `(?:\s*,\s*` + seedLiteral + `)*\s*\)`
)

var (
	createFreshTable = regexp.MustCompile(`^\s*(?i:CREATE\s+TABLE)\s+(` + sqlName + `)\s*\(`)
	seedFreshTable   = regexp.MustCompile(`^\s*(?i:INSERT\s+INTO)\s+(` + sqlName + `)\s*` +
		`(?:\(\s*` + sqlName + `(?:\s*,\s*` + sqlName + `)*\s*\)\s*)?` +
		`(?i:VALUES)\s*` + seedRow + `(?:\s*,\s*` + seedRow + `)*\s*$`)
)

type sqlStatement struct {
	words []string
	sql   string
}

func additive(words []string) bool {
	if len(words) < 2 {
		return false
	}
	for _, token := range []string{"DROP", "TRUNCATE", "DELETE", "UPDATE", "REPLACE", "CASCADE", "AS", "DO", "EXECUTE", "CALL", "SELECT"} {
		if slices.Contains(words, token) {
			return false
		}
	}
	switch words[0] {
	case "CREATE":
		if slices.Contains(words, "TEMP") || slices.Contains(words, "TEMPORARY") {
			return false
		}
		if words[1] == "UNIQUE" {
			return len(words) > 2 && words[2] == "INDEX"
		}
		return slices.Contains([]string{"TABLE", "INDEX", "SCHEMA", "TYPE", "SEQUENCE"}, words[1])
	case "ALTER":
		// An ADD can share a statement with a change to existing columns,
		// constraints or triggers. Require review of mixed or opaque forms.
		for _, token := range []string{"ALTER", "RENAME", "OWNER", "DISABLE", "ENABLE", "ATTACH", "DETACH", "SET", "RESET", "VALIDATE", "CLUSTER", "INHERIT", "FORCE", "REPLICA"} {
			if slices.Contains(words[2:], token) {
				return false
			}
		}
		return words[1] == "TABLE" && slices.Contains(words, "ADD")
	default:
		return false
	}
}

// Recognize statement boundaries without treating literals, dollar-quoted blocks,
// escaped strings, identifier quotes or nested comments as executable SQL.
func scanStatements(sql string) ([]sqlStatement, error) {
	var result []sqlStatement
	var words []string
	other := false
	start := 0
	flush := func(end int) {
		if len(words) > 0 {
			result = append(result, sqlStatement{words, sql[start:end]})
		} else if other {
			result = append(result, sqlStatement{[]string{"OPAQUE"}, sql[start:end]})
		}
		start = end + 1
		words = nil
		other = false
	}
	for i := 0; i < len(sql); {
		switch {
		case strings.HasPrefix(sql[i:], "--"):
			if end := strings.IndexByte(sql[i:], '\n'); end >= 0 {
				i += end + 1
			} else {
				i = len(sql)
			}
		case strings.HasPrefix(sql[i:], "/*"):
			i += 2
			depth := 1
			for i < len(sql) && depth > 0 {
				if strings.HasPrefix(sql[i:], "/*") {
					depth++
					i += 2
				} else if strings.HasPrefix(sql[i:], "*/") {
					depth--
					i += 2
				} else {
					i++
				}
			}
			if depth != 0 {
				return nil, errors.New("unterminated SQL comment")
			}
		case sql[i] == '\'' || sql[i] == '"':
			quote := sql[i]
			escaped := quote == '\'' && i > 0 && (sql[i-1] == 'E' || sql[i-1] == 'e') && (i == 1 || !identifierByte(sql[i-2]))
			i++
			closed := false
			for i < len(sql) {
				if escaped && sql[i] == '\\' && i+1 < len(sql) {
					i += 2
					continue
				}
				if sql[i] != quote {
					i++
					continue
				}
				i++
				if i < len(sql) && sql[i] == quote {
					i++
					continue
				}
				closed = true
				break
			}
			if !closed {
				return nil, errors.New("unterminated SQL quote")
			}
			other = true
		case sql[i] == '$':
			end := i + 1
			for end < len(sql) && identifierByte(sql[end]) {
				end++
			}
			if end < len(sql) && sql[end] == '$' {
				delimiter := sql[i : end+1]
				match := strings.Index(sql[end+1:], delimiter)
				if match < 0 {
					return nil, errors.New("unterminated dollar-quoted SQL")
				}
				i = end + 1 + match + len(delimiter)
			} else {
				i++
			}
			other = true
		case sql[i] == ';':
			flush(i)
			i++
		case identifierByte(sql[i]):
			if len(words) == 0 && !other {
				start = i
			}
			begin := i
			for i < len(sql) && identifierByte(sql[i]) {
				i++
			}
			words = append(words, strings.ToUpper(sql[begin:i]))
		default:
			if !strings.ContainsRune(" \t\r\n", rune(sql[i])) {
				other = true
			}
			i++
		}
	}
	flush(len(sql))
	return result, nil
}

func identifierByte(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_'
}
