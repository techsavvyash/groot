// Package config validates and atomically publishes typed configuration snapshots.
package config

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Condition makes a required key conditional on a startup provider or enum selector.
type Condition struct {
	Key    string `json:"key"`
	Equals string `json:"equals"`
}

// Definition is the portable declaration for a configuration key. Min and Max
// use nanoseconds for durations.
type Definition struct {
	Key         string     `json:"key"`
	Type        string     `json:"type"`
	Default     any        `json:"default,omitempty"`
	Min         *int64     `json:"min,omitempty"`
	Max         *int64     `json:"max,omitempty"`
	Required    bool       `json:"required,omitempty"`
	Sensitive   bool       `json:"sensitive,omitempty"`
	Lifecycle   string     `json:"lifecycle"`
	Values      []string   `json:"values,omitempty"`
	Aliases     []string   `json:"aliases,omitempty"`
	Description string     `json:"description,omitempty"`
	When        *Condition `json:"when,omitempty"`

	key, selector *identity
	invalid       string
}

// UnmarshalJSON preserves int64 defaults that cannot be represented by float64.
func (d *Definition) UnmarshalJSON(data []byte) error {
	type plain Definition
	var def plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&def); err != nil {
		return err
	}
	*d = Definition(def)
	return nil
}

// MarshalJSON excludes sensitive defaults even for an invalid declaration.
func (d Definition) MarshalJSON() ([]byte, error) {
	type plain Definition
	if d.Sensitive {
		d.Default = nil
	}
	return json.Marshal(plain(d))
}

// Declaration is a typed key or a group of keys.
type Declaration interface {
	definitions(prefix string) []Definition
}

type identity struct{ name string }

// Key is an immutable typed handle to a configuration value.
type Key[T any] struct {
	def Definition
}

// Get returns the typed value or the zero value for an absent optional key.
func (k Key[T]) Get(snapshot Snapshot) T {
	value, _ := k.Lookup(snapshot)
	return value
}

// Lookup reports whether the key has an effective value.
func (k Key[T]) Lookup(snapshot Snapshot) (T, bool) {
	name, bound := snapshot.definitions.keys[k.def.key]
	if !bound {
		var zero T
		return zero, false
	}
	value, ok := snapshot.entries[name].value.(T)
	return value, ok
}

func (k Key[T]) definitions(prefix string) []Definition {
	def := copyDefinition(k.def)
	def.Key = joinKey(prefix, def.Key)
	for index, alias := range def.Aliases {
		if !strings.HasPrefix(alias, "GROOT_") {
			def.Aliases[index] = joinKey(prefix, alias)
		}
	}
	if k.def.Key == "" {
		def.invalid = "missing configuration key name"
	}
	return []Definition{def}
}

// Schema groups declarations, using a dotted key prefix for nested definitions.
type Schema struct {
	prefix       string
	declarations []Declaration
}

func Group(prefix string, declarations ...Declaration) *Schema {
	return &Schema{prefix: prefix, declarations: append([]Declaration(nil), declarations...)}
}

func (s *Schema) definitions(prefix string) []Definition {
	prefix = joinKey(prefix, s.prefix)
	var definitions []Definition
	for _, declaration := range s.declarations {
		definitions = append(definitions, declaration.definitions(prefix)...)
	}
	return definitions
}

// Definitions returns independent declarations for loading or serialization.
func (s *Schema) Definitions() []Definition {
	definitions := s.definitions("")
	keys := make(map[*identity]string, len(definitions))
	for _, def := range definitions {
		keys[def.key] = def.Key
	}
	for index := range definitions {
		def := &definitions[index]
		if def.selector != nil {
			if key, found := keys[def.selector]; found {
				def.When.Key = key
			} else {
				def.invalid = "conditional selector is absent from the schema"
			}
		}
	}
	slices.SortFunc(definitions, func(left, right Definition) int { return strings.Compare(left.Key, right.Key) })
	return definitions
}

func joinKey(prefix, name string) string {
	if prefix == "" {
		return name
	}
	if name == "" {
		return prefix
	}
	return prefix + "." + name
}

func copyDefinition(def Definition) Definition {
	def.Values = append([]string(nil), def.Values...)
	def.Aliases = append([]string(nil), def.Aliases...)
	if def.Min != nil {
		min := *def.Min
		def.Min = &min
	}
	if def.Max != nil {
		max := *def.Max
		def.Max = &max
	}
	if def.When != nil {
		condition := *def.When
		def.When = &condition
	}
	return def
}

// Option describes a key's default, constraints or lifecycle.
type Option interface{ apply(*Definition) }

type optionFunc func(*Definition)

func (f optionFunc) apply(d *Definition) { f(d) }

func Default(value any) Option { return optionFunc(func(d *Definition) { d.Default = value }) }

type bound interface{ ~int | ~int64 }

func Min[T bound](value T) Option {
	return optionFunc(func(d *Definition) { n := int64(value); d.Min = &n })
}
func Max[T bound](value T) Option {
	return optionFunc(func(d *Definition) { n := int64(value); d.Max = &n })
}

func Required() Option    { return optionFunc(func(d *Definition) { d.Required = true }) }
func Sensitive() Option   { return optionFunc(func(d *Definition) { d.Sensitive = true }) }
func StartupOnly() Option { return optionFunc(func(d *Definition) { d.Lifecycle = "startup" }) }
func Reloadable() Option  { return optionFunc(func(d *Definition) { d.Lifecycle = "reloadable" }) }
func Description(text string) Option {
	return optionFunc(func(d *Definition) { d.Description = text })
}

func Aliases(names ...string) Option {
	aliases := append([]string(nil), names...)
	return optionFunc(func(d *Definition) { d.Aliases = append(d.Aliases, aliases...) })
}

func Values(names ...string) []string { return append([]string(nil), names...) }

type selector interface{ string | Key[string] }

func RequiredWhen[S selector](key S, equals string) Option {
	return optionFunc(func(d *Definition) {
		d.Required = true
		switch key := any(key).(type) {
		case string:
			d.When = &Condition{Key: key, Equals: equals}
			d.selector = nil
		case Key[string]:
			d.When = &Condition{Key: key.def.Key, Equals: equals}
			d.selector = key.def.key
		}
	})
}

func key[T any](name, kind string, values []string, options []Option) Key[T] {
	def := Definition{Key: name, Type: kind, Lifecycle: "startup", Values: append([]string(nil), values...)}
	for _, option := range options {
		if option == nil {
			def.invalid = "missing declaration option"
			continue
		}
		option.apply(&def)
	}
	def.key = &identity{name: name}
	if duration, ok := def.Default.(time.Duration); ok && kind == "duration" {
		def.Default = duration.String()
	}
	if def.Sensitive && def.Default != nil {
		def.invalid = "sensitive keys cannot declare a default"
		def.Default = nil
	}
	return Key[T]{def: def}
}

func Bool(name string, options ...Option) Key[bool]   { return key[bool](name, "bool", nil, options) }
func Int(name string, options ...Option) Key[int]     { return key[int](name, "int", nil, options) }
func Int64(name string, options ...Option) Key[int64] { return key[int64](name, "int64", nil, options) }
func String(name string, options ...Option) Key[string] {
	return key[string](name, "string", nil, options)
}
func Duration(name string, options ...Option) Key[time.Duration] {
	return key[time.Duration](name, "duration", nil, options)
}
func Secret(name string, options ...Option) Key[string] {
	return key[string](name, "string", nil, append(append([]Option(nil), options...), Sensitive()))
}
func Enum(name string, values []string, options ...Option) Key[string] {
	return key[string](name, "enum", values, options)
}

// Provider declares a startup selector for implementations of T.
func Provider[T any](name string, values []string, options ...Option) Key[string] {
	return key[string](name, "provider", values, options)
}

// Name resolves the fully qualified name of a typed key in a declaration list.
func (k Key[T]) Name(definitions []Definition) (string, bool) {
	if k.def.key != nil {
		for _, def := range definitions {
			if def.key == k.def.key {
				return def.Key, true
			}
		}
	}
	return "", false
}
