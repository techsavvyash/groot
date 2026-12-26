package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	keyPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)*$`)
	envPattern = regexp.MustCompile(`^GROOT_[A-Z0-9_]+$`)
)

// Diagnostic identifies a configuration failure without including a supplied value.
type Diagnostic struct {
	Key     string `json:"key,omitempty"`
	Source  string `json:"source,omitempty"`
	Message string `json:"message"`
}

func (d Diagnostic) Error() string {
	switch {
	case d.Key != "" && d.Source != "":
		return fmt.Sprintf("%s (%s): %s", d.Key, d.Source, d.Message)
	case d.Key != "":
		return d.Key + ": " + d.Message
	case d.Source != "":
		return d.Source + ": " + d.Message
	default:
		return d.Message
	}
}

// EnvironmentKey is the canonical environment variable for a configuration key.
func EnvironmentKey(key string) string {
	return "GROOT_" + strings.ToUpper(strings.NewReplacer(".", "__", "-", "_").Replace(key))
}

type definitions struct {
	sorted  []Definition
	byKey   map[string]Definition
	aliases map[string]string
	env     map[string]string
	keys    map[*identity]string
}

// ValidateDefinitions checks declaration identity, constraints and defaults.
func ValidateDefinitions(input []Definition) error {
	_, err := compile(input)
	return err
}

func compile(input []Definition) (definitions, error) {
	compiled := definitions{
		sorted:  make([]Definition, 0, len(input)),
		byKey:   make(map[string]Definition, len(input)),
		aliases: make(map[string]string),
		env:     make(map[string]string),
		keys:    make(map[*identity]string),
	}
	for _, item := range input {
		def := copyDefinition(item)
		if err := validateDefinition(def); err != nil {
			return definitions{}, err
		}
		if _, exists := compiled.byKey[def.Key]; exists {
			return definitions{}, Diagnostic{Key: def.Key, Message: "duplicate declaration"}
		}
		if def.key != nil {
			if _, exists := compiled.keys[def.key]; exists {
				return definitions{}, Diagnostic{Key: def.Key, Message: "typed key used more than once"}
			}
			compiled.keys[def.key] = def.Key
		}
		compiled.byKey[def.Key] = def
		compiled.sorted = append(compiled.sorted, def)
	}
	slices.SortFunc(compiled.sorted, func(left, right Definition) int { return strings.Compare(left.Key, right.Key) })
	for _, def := range compiled.sorted {
		if def.When != nil {
			if err := validateCondition(def, compiled.byKey); err != nil {
				return definitions{}, err
			}
		}
		if err := compiled.registerName(def.Key, def.Key); err != nil {
			return definitions{}, err
		}
		for _, alias := range def.Aliases {
			if err := compiled.registerName(def.Key, alias); err != nil {
				return definitions{}, err
			}
		}
	}
	return compiled, nil
}

func (d definitions) registerName(key, name string) error {
	if !envPattern.MatchString(name) {
		if !keyPattern.MatchString(name) {
			return Diagnostic{Key: key, Message: "invalid alias"}
		}
		if _, exists := d.aliases[name]; exists {
			return Diagnostic{Key: key, Message: "configuration name or alias is already assigned"}
		}
		d.aliases[name] = key
		name = EnvironmentKey(name)
	}
	if _, exists := d.env[name]; exists {
		return Diagnostic{Key: key, Message: "environment variable name or alias is already assigned"}
	}
	d.env[name] = key
	return nil
}

func validateDefinition(d Definition) error {
	invalid := func(message string) error { return Diagnostic{Key: d.Key, Message: message} }
	if !keyPattern.MatchString(d.Key) {
		return Diagnostic{Message: "invalid configuration key name"}
	}
	if d.invalid != "" {
		return invalid(d.invalid)
	}
	switch d.Type {
	case "bool", "string", "int", "int64", "duration", "enum", "provider":
	default:
		return invalid("unsupported configuration type")
	}
	if d.Lifecycle != "startup" && d.Lifecycle != "reloadable" {
		return invalid("lifecycle must be startup or reloadable")
	}
	if d.Type == "provider" && (d.Lifecycle != "startup" || d.Sensitive) {
		return invalid("provider selectors must be startup-only and non-sensitive")
	}
	if d.Min != nil || d.Max != nil {
		if d.Type != "int" && d.Type != "int64" && d.Type != "duration" {
			return invalid("minimum and maximum require a numeric or duration key")
		}
		if d.Min != nil && d.Max != nil && *d.Min > *d.Max {
			return invalid("minimum exceeds maximum")
		}
	}
	if d.Type == "enum" || d.Type == "provider" {
		if len(d.Values) == 0 {
			return invalid("selector requires permitted values")
		}
		values := make(map[string]struct{}, len(d.Values))
		for _, value := range d.Values {
			if value == "" || strings.TrimSpace(value) != value {
				return invalid("invalid permitted value")
			}
			if _, exists := values[value]; exists {
				return invalid("duplicate permitted value")
			}
			values[value] = struct{}{}
		}
	} else if len(d.Values) != 0 {
		return invalid("permitted values require an enum or provider key")
	}
	if d.Default != nil {
		if d.Sensitive {
			return invalid("sensitive keys cannot declare a default")
		}
		if _, err := parseValue(d, d.Default, d.Type == "int" || d.Type == "int64"); err != nil {
			return invalid("invalid default: " + err.Error())
		}
	}
	return nil
}

func validateCondition(d Definition, all map[string]Definition) error {
	selector, ok := all[d.When.Key]
	if !d.Required || !ok || selector.When != nil || selector.Sensitive || selector.Lifecycle != "startup" ||
		(selector.Type != "provider" && selector.Type != "enum") || !slices.Contains(selector.Values, d.When.Equals) {
		return Diagnostic{Key: d.Key, Message: "required condition must reference a permitted value of an unconditional startup selector"}
	}
	return nil
}

func parseValue(def Definition, raw any, fromEnv bool) (any, error) {
	switch def.Type {
	case "string", "enum", "provider":
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("expected a string")
		}
		if def.Type != "string" && !slices.Contains(def.Values, value) {
			return nil, errors.New("expected one of the declared values")
		}
		return value, nil
	case "bool":
		if value, ok := raw.(bool); ok {
			return value, nil
		}
		if text, ok := raw.(string); ok && fromEnv {
			switch text {
			case "true":
				return true, nil
			case "false":
				return false, nil
			}
		}
		return nil, errors.New("expected true or false")
	case "duration":
		text, ok := raw.(string)
		if !ok {
			return nil, errors.New("expected a duration string")
		}
		value, err := time.ParseDuration(text)
		if err != nil {
			return nil, errors.New("expected a duration string such as 30s")
		}
		return value, checkBounds(def, int64(value))
	default:
		value, ok := integer(raw, fromEnv)
		if !ok {
			return nil, errors.New("expected an integer within the supported range")
		}
		if err := checkBounds(def, value); err != nil {
			return nil, err
		}
		if def.Type == "int" {
			if int64(int(value)) != value {
				return nil, errors.New("expected an integer within the supported range")
			}
			return int(value), nil
		}
		return value, nil
	}
}

func integer(raw any, fromEnv bool) (int64, bool) {
	switch value := raw.(type) {
	case int:
		return int64(value), true
	case int64:
		return value, true
	case int32:
		return int64(value), true
	case uint64:
		const maxInt64 = uint64(1<<63 - 1)
		return int64(value), value <= maxInt64
	case json.Number:
		result, err := value.Int64()
		return result, err == nil
	case string:
		if fromEnv {
			result, err := strconv.ParseInt(value, 10, 64)
			return result, err == nil
		}
	}
	return 0, false
}

func checkBounds(def Definition, value int64) error {
	if def.Min != nil && value < *def.Min {
		return errors.New("value is below the declared minimum")
	}
	if def.Max != nil && value > *def.Max {
		return errors.New("value exceeds the declared maximum")
	}
	return nil
}
