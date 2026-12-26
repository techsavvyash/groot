package config

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const Redacted = "[REDACTED]"

// Options identifies the configuration directory and external sources. The
// environment defaults to GROOT_ENV or development. Deployments should set it
// explicitly, since development reads config/local.yaml.
type Options struct {
	Dir       string
	Env       string
	LookupEnv func(string) (string, bool)
	External  []ExternalProvider
	Strict    bool
	// ProviderRequirements identifies graph selectors that are active. An
	// absent key keeps its normal requiredness. The callback only reads parsed
	// selectors before dependent requirements are validated.
	ProviderRequirements func(Snapshot) (map[string]bool, error)
}

// ExternalProvider returns values indexed by canonical keys or dotted aliases.
// Providers execute in order, and a provider must stop mutating its result
// before returning. Errors are reported without provider-supplied text.
type ExternalProvider interface {
	Load(context.Context) (map[string]any, error)
}

type ExternalFunc func(context.Context) (map[string]any, error)

func (f ExternalFunc) Load(ctx context.Context) (map[string]any, error) { return f(ctx) }

type entry struct {
	value  any
	source string
}

// Snapshot is a read-only view of a complete validated configuration.
type Snapshot struct {
	entries     map[string]entry
	definitions definitions
}

func (s Snapshot) String() string {
	return fmt.Sprintf("config.Snapshot(%d keys)", len(s.definitions.sorted))
}
func (s Snapshot) GoString() string { return s.String() }

// Explanation is the effective configuration and its provenance. Sensitive
// values always use Redacted when present.
type Explanation struct {
	Key       string `json:"key"`
	Value     any    `json:"value,omitempty"`
	Source    string `json:"source,omitempty"`
	Present   bool   `json:"present"`
	Sensitive bool   `json:"sensitive"`
}

func (s Snapshot) Explain(key string) (Explanation, bool) {
	def, declared := s.definitions.byKey[key]
	if !declared {
		return Explanation{}, false
	}
	effective, present := s.entries[key]
	result := Explanation{Key: def.Key, Source: effective.source, Sensitive: def.Sensitive, Present: present}
	if present {
		switch value := effective.value.(type) {
		case time.Duration:
			result.Value = value.String()
		default:
			result.Value = value
		}
		if def.Sensitive {
			result.Value = Redacted
		}
	}
	return result, true
}

// EqualValue compares effective values, including sensitive values, without
// returning either value. Source changes can be compared separately via Explain.
func (s Snapshot) EqualValue(other Snapshot, key string) bool {
	left, leftPresent := s.entries[key]
	right, rightPresent := other.entries[key]
	return leftPresent == rightPresent && left.value == right.value
}

// Explanations returns all declarations, sorted by key.
func (s Snapshot) Explanations() []Explanation {
	results := make([]Explanation, 0, len(s.definitions.sorted))
	for _, def := range s.definitions.sorted {
		result, _ := s.Explain(def.Key)
		results = append(results, result)
	}
	return results
}

// Store publishes complete snapshots. A Store must not be copied.
type Store struct {
	options     Options
	definitions definitions
	current     atomic.Pointer[Snapshot]
	reload      sync.Mutex
}

func (s *Store) String() string   { return s.Snapshot().String() }
func (s *Store) GoString() string { return s.String() }

var environmentPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// Load validates declarations and loads the initial snapshot before returning.
func Load(ctx context.Context, declarations []Definition, options Options) (*Store, error) {
	defs, err := compile(declarations)
	if err != nil {
		return nil, err
	}
	if options.Dir == "" {
		options.Dir = "config"
	}
	options.Dir, err = filepath.Abs(options.Dir)
	if err != nil {
		return nil, errors.New("resolve configuration directory")
	}
	if options.Env == "" {
		lookup := options.LookupEnv
		if lookup == nil {
			lookup = os.LookupEnv
		}
		if value, ok := lookup("GROOT_ENV"); ok {
			options.Env = value
		}
	}
	if options.Env == "" {
		options.Env = "development"
	}
	if !environmentPattern.MatchString(options.Env) || options.Env == "default" || options.Env == "local" {
		return nil, Diagnostic{Source: "GROOT_ENV", Message: "invalid configuration environment"}
	}
	options.External = append([]ExternalProvider(nil), options.External...)
	store := &Store{options: options, definitions: defs}
	if err := store.Reload(ctx); err != nil {
		return nil, err
	}
	return store, nil
}

// Snapshot returns the current view. Capture it once per operation for a
// consistent reading of any number of keys.
func (s *Store) Snapshot() Snapshot {
	if current := s.current.Load(); current != nil {
		return *current
	}
	return Snapshot{}
}

type snapshotContextKey struct{}

// Pin associates the current snapshot with the returned context. An existing
// pinned snapshot stays in use for the operation and its nested calls.
func (s *Store) Pin(ctx context.Context) context.Context {
	if _, ok := FromContext(ctx); ok {
		return ctx
	}
	return context.WithValue(ctx, snapshotContextKey{}, s.Snapshot())
}

func FromContext(ctx context.Context) (Snapshot, bool) {
	value, ok := ctx.Value(snapshotContextKey{}).(Snapshot)
	return value, ok
}

// Reload validates all effective values and startup-only settings before
// publishing a replacement. A failure leaves every previous value available.
func (s *Store) Reload(ctx context.Context) error {
	s.reload.Lock()
	defer s.reload.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	next, err := resolve(ctx, s.definitions, s.options)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if previous := s.current.Load(); previous != nil {
		for _, def := range s.definitions.sorted {
			prior, had := previous.entries[def.Key]
			value, has := next.entries[def.Key]
			if def.Lifecycle == "startup" && (has != had || prior.value != value.value) {
				return Diagnostic{Key: def.Key, Source: value.source, Message: "startup-only value changed; restart required"}
			}
		}
		if maps.Equal(previous.entries, next.entries) {
			return nil
		}
	}
	s.current.Store(&next)
	return nil
}

// Watch polls all sources until cancellation. It reports reload errors on a
// buffered channel that closes on cancellation. A slow consumer may miss errors.
func (s *Store) Watch(ctx context.Context, interval time.Duration) <-chan error {
	reports := make(chan error, 1)
	if interval <= 0 {
		reports <- errors.New("configuration watch interval must be positive")
		close(reports)
		return reports
	}
	go func() {
		defer close(reports)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.Reload(ctx); err != nil && ctx.Err() == nil {
					select {
					case reports <- err:
					default:
					}
				}
			}
		}
	}()
	return reports
}

type candidate struct {
	value        any
	source       string
	parseStrings bool
}

func resolve(ctx context.Context, defs definitions, options Options) (Snapshot, error) {
	candidates := make(map[string]candidate, len(defs.sorted))
	for _, def := range defs.sorted {
		if def.Default != nil {
			candidates[def.Key] = candidate{value: def.Default, source: "default", parseStrings: def.Type == "int" || def.Type == "int64"}
		}
	}
	files := []string{"default.yaml", options.Env + ".yaml"}
	if options.Env == "development" {
		files = append(files, "local.yaml")
	}
	for _, file := range files {
		layer, err := readYAML(filepath.Join(options.Dir, file), file)
		if err != nil {
			return Snapshot{}, err
		}
		if err := overlay(candidates, layer, defs.aliases, file, options.Strict, false); err != nil {
			return Snapshot{}, err
		}
	}
	for index, load := range options.External {
		if err := ctx.Err(); err != nil {
			return Snapshot{}, err
		}
		source := fmt.Sprintf("external[%d]", index+1)
		if load == nil {
			return Snapshot{}, Diagnostic{Source: source, Message: "external provider is missing"}
		}
		values, err := load.Load(ctx)
		if err != nil {
			return Snapshot{}, Diagnostic{Source: source, Message: "external provider could not be loaded"}
		}
		if err := overlay(candidates, values, defs.aliases, source, options.Strict, true); err != nil {
			return Snapshot{}, err
		}
	}
	if err := overlayEnvironment(candidates, defs.env, options.LookupEnv); err != nil {
		return Snapshot{}, err
	}
	return materialize(defs, candidates, options.ProviderRequirements)
}

func materialize(defs definitions, candidates map[string]candidate, requirements func(Snapshot) (map[string]bool, error)) (Snapshot, error) {
	snapshot := Snapshot{entries: make(map[string]entry, len(candidates)), definitions: defs}
	for _, def := range defs.sorted {
		supplied, present := candidates[def.Key]
		if present {
			value, err := parseValue(def, supplied.value, supplied.parseStrings)
			if err != nil {
				return Snapshot{}, Diagnostic{Key: def.Key, Source: supplied.source, Message: err.Error()}
			}
			snapshot.entries[def.Key] = entry{value: value, source: supplied.source}
		}
	}
	var activeProviders map[string]bool
	if requirements != nil {
		var err error
		activeProviders, err = requirements(snapshot)
		if err != nil {
			return Snapshot{}, err
		}
	}
	for _, def := range defs.sorted {
		if !def.Required || (def.When != nil && snapshot.entries[def.When.Key].value != def.When.Equals) {
			continue
		}
		selector := def.Key
		if def.When != nil {
			selector = def.When.Key
		}
		if active, supplied := activeProviders[selector]; supplied && !active {
			continue
		}
		value, exists := snapshot.entries[def.Key]
		if !exists || value.value == "" {
			return Snapshot{}, Diagnostic{Key: def.Key, Source: value.source, Message: "required configuration is missing"}
		}
	}
	return snapshot, nil
}

func overlayEnvironment(target map[string]candidate, declared map[string]string, lookup func(string) (string, bool)) error {
	if lookup == nil {
		current := make(map[string]string)
		for _, item := range os.Environ() {
			name, value, _ := strings.Cut(item, "=")
			current[name] = value
		}
		lookup = func(name string) (string, bool) { value, ok := current[name]; return value, ok }
	}
	assigned := make(map[string]bool, len(declared))
	for _, name := range sortedKeys(declared) {
		if value, ok := lookup(name); ok {
			key := declared[name]
			if assigned[key] {
				return Diagnostic{Key: key, Source: name, Message: "key is set by multiple environment variables"}
			}
			assigned[key] = true
			target[key] = candidate{value: value, source: name, parseStrings: true}
		}
	}
	return nil
}
