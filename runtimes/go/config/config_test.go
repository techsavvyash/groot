package config_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/techsavvyash/groot/runtimes/go/config"
)

func noEnvironment(string) (string, bool) { return "", false }

func writeFile(t *testing.T, dir, file, contents string) {
	t.Helper()
	temporary := filepath.Join(dir, file+".tmp")
	if err := os.WriteFile(temporary, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temporary, filepath.Join(dir, file)); err != nil {
		t.Fatal(err)
	}
}

func TestTypedConfigurationPrecedence(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "default.yaml", "account-name:\n  max_amount: 20\n")
	writeFile(t, dir, "development.yaml", "account-name:\n  legacy_max_amount: 30\n")
	writeFile(t, dir, "local.yaml", "account-name:\n  max_amount: 40\n")
	writeFile(t, dir, "production.yaml", "account-name:\n  max_amount: 70\n")

	maximum := config.Int64("max_amount", config.Default(10), config.Min(1), config.Max(100), config.Reloadable(),
		config.Aliases("legacy_max_amount", "GROOT_OLD_MAX_AMOUNT"))
	retries := config.Int("retries", config.Default(0))
	timeout := config.Duration("timeout", config.Default(2*time.Second), config.Min(time.Second))
	refunds := config.Bool("refunds", config.Default(false))
	note := config.String("note")
	schema := config.Group("account-name", maximum, retries, timeout, refunds, note)
	options := config.Options{Dir: dir, LookupEnv: noEnvironment, Strict: true}
	assertValue := func(options config.Options, want int64, source string) {
		t.Helper()
		store, err := config.Load(ctx, schema.Definitions(), options)
		if err != nil {
			t.Fatal(err)
		}
		snapshot := store.Snapshot()
		if got := maximum.Get(snapshot); got != want {
			t.Errorf("max amount = %d, want %d", got, want)
		}
		explanation, ok := snapshot.Explain("account-name.max_amount")
		if !ok || explanation.Source != source || explanation.Value != want || !explanation.Present {
			t.Errorf("unexpected explanation %+v", explanation)
		}
		if retries.Get(snapshot) != 0 || timeout.Get(snapshot) != 2*time.Second || refunds.Get(snapshot) {
			t.Error("typed defaults were not preserved")
		}
		if _, ok := note.Lookup(snapshot); ok {
			t.Error("optional key should be absent")
		}
	}
	assertValue(config.Options{Dir: t.TempDir(), LookupEnv: noEnvironment}, 10, "default")
	assertValue(config.Options{Dir: dir, Env: "test", LookupEnv: noEnvironment}, 20, "default.yaml")
	assertValue(options, 40, "local.yaml")
	production := options
	production.Env = "production"
	assertValue(production, 70, "production.yaml")

	options.External = []config.ExternalProvider{
		config.ExternalFunc(func(context.Context) (map[string]any, error) {
			return map[string]any{"account-name.max_amount": "50"}, nil
		}),
		config.ExternalFunc(func(context.Context) (map[string]any, error) {
			return map[string]any{"account-name.legacy_max_amount": int64(55)}, nil
		}),
	}
	assertValue(options, 55, "external[2]")
	options.LookupEnv = func(key string) (string, bool) { return "60", key == "GROOT_OLD_MAX_AMOUNT" }
	assertValue(options, 60, "GROOT_OLD_MAX_AMOUNT")
	options.LookupEnv = func(key string) (string, bool) { return "65", key == "GROOT_ACCOUNT_NAME__MAX_AMOUNT" }
	assertValue(options, 65, "GROOT_ACCOUNT_NAME__MAX_AMOUNT")

	if err := os.Remove(filepath.Join(dir, "local.yaml")); err != nil {
		t.Fatal(err)
	}
	assertValue(config.Options{Dir: dir, LookupEnv: noEnvironment}, 30, "development.yaml")
}

func TestProviderRequirementsAndSecretRedaction(t *testing.T) {
	ctx := context.Background()
	selector := config.Provider[interface{ Save() }]("provider", config.Values("memory", "postgres"), config.Default("memory"))
	dsn := config.Secret("dsn", config.RequiredWhen(selector, "postgres"), config.Reloadable())
	definitions := config.Group("",
		config.Group("payments", config.Group("storage", selector)),
		config.Group("postgres", dsn),
	).Definitions()
	options := config.Options{Dir: t.TempDir(), LookupEnv: noEnvironment, Env: "production"}
	current := map[string]string{}
	options.LookupEnv = func(key string) (string, bool) { value, ok := current[key]; return value, ok }
	initial, err := config.Load(ctx, definitions, options)
	if err != nil || selector.Get(initial.Snapshot()) != "memory" {
		t.Fatalf("memory provider failed to load: %v", err)
	}
	if got, ok := initial.Snapshot().Explain("postgres.dsn"); !ok || got.Present || !got.Sensitive {
		t.Fatalf("inactive credential explanation = %+v", got)
	}
	current["GROOT_PAYMENTS__STORAGE__PROVIDER"] = "postgres"
	if _, err := config.Load(ctx, definitions, options); err == nil || !strings.Contains(err.Error(), "postgres.dsn") {
		t.Fatalf("expected active credential requirement, got %v", err)
	}
	current["GROOT_POSTGRES__DSN"] = ""
	if _, err := config.Load(ctx, definitions, options); err == nil {
		t.Fatal("empty credential passed active requirement")
	}
	const oldSecret = "hidden-credential-first"
	const newSecret = "hidden-credential-second"
	current["GROOT_POSTGRES__DSN"] = oldSecret
	store, err := config.Load(ctx, definitions, options)
	if err != nil {
		t.Fatal(err)
	}
	before := store.Snapshot()
	explanation, _ := before.Explain("postgres.dsn")
	if dsn.Get(before) != oldSecret || explanation.Value != config.Redacted {
		t.Fatal("typed or explained secret value is incorrect")
	}
	current["GROOT_POSTGRES__DSN"] = newSecret
	if err := store.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	after := store.Snapshot()
	if before.EqualValue(after, "postgres.dsn") || dsn.Get(after) != newSecret {
		t.Fatal("secret presented stale value after reload")
	}

	current["GROOT_PAYMENTS__STORAGE__PROVIDER"] = "memory"
	if err := store.Reload(ctx); err == nil || selector.Get(store.Snapshot()) != "postgres" {
		t.Fatal("startup provider cannot change after publication")
	}

	portable, err := json.Marshal(after.Explanations())
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{string(portable), fmt.Sprintf("%+v %#v %#v", after, after, store)} {
		if strings.Contains(output, oldSecret) || strings.Contains(output, newSecret) {
			t.Fatal("secret leaked through configuration report")
		}
	}
}

func TestDefinitionSerializationAndImmutability(t *testing.T) {
	ctx := context.Background()
	enum := []string{"first", "second"}
	selected := config.Enum("selected", enum, config.Default("first"))
	maximum := config.Int64("maximum", config.Default(int64(9223372036854775807)), config.Min(3), config.Aliases("old"))
	schema := config.Group("sample", selected, maximum)
	enum[0] = "changed"
	definitions := schema.Definitions()
	definitions[0].Aliases[0] = "broken"
	*definitions[0].Min = 40
	definitions[1].Values[0] = "broken"
	definitions = schema.Definitions()
	if definitions[0].Aliases[0] != "sample.old" || *definitions[0].Min != 3 || definitions[1].Values[0] != "first" {
		t.Fatal("schema declaration was mutable through a returned definition")
	}

	data, err := json.Marshal(definitions)
	if err != nil {
		t.Fatal(err)
	}
	var portable []config.Definition
	if err := json.Unmarshal(data, &portable); err != nil {
		t.Fatal(err)
	}
	store, err := config.Load(ctx, portable, config.Options{Dir: t.TempDir(), LookupEnv: noEnvironment})
	if err != nil {
		t.Fatal(err)
	}
	value, _ := store.Snapshot().Explain("sample.maximum")
	if value.Value != int64(9223372036854775807) {
		t.Fatalf("int64 changed during portable round trip: %+v", value)
	}

	const secret = "sensitive-default"
	decl := config.Group("sample", config.Secret("dsn", config.Default(secret))).Definitions()
	err = config.ValidateDefinitions(decl)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("expected a redacted schema error, got %v", err)
	}
	data, err = json.Marshal(decl)
	if err != nil || strings.Contains(string(data), secret) {
		t.Fatal("unexpected secret in portable definitions")
	}
}

func TestSafeLayerDiagnostics(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	protected := config.Int("protected", config.Sensitive(), config.Aliases("legacy"))
	definitions := config.Group("app", protected).Definitions()
	options := config.Options{Dir: dir, LookupEnv: noEnvironment, Strict: true}
	const hidden = "hidden-raw-input"
	cases := []struct{ yaml, want string }{
		{"app: {protected: " + hidden + "}\n", "expected an integer"},
		{"app: {protected: 3, legacy: 4}\n", "key and alias"},
		{"app: {unknown: " + hidden + "}\n", "unknown configuration key"},
		{"app: {protected: 3, protected: 4}\n", "duplicate YAML"},
		{"app: {protected: [" + hidden + "\n", "invalid YAML"},
	}
	for _, test := range cases {
		writeFile(t, dir, "default.yaml", test.yaml)
		_, err := config.Load(ctx, definitions, options)
		if err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), hidden) {
			t.Errorf("want %q without supplied value, got %v", test.want, err)
		}
	}
	writeFile(t, dir, "default.yaml", "{}\n")
	options.External = []config.ExternalProvider{config.ExternalFunc(func(context.Context) (map[string]any, error) {
		return nil, errors.New(hidden)
	})}
	if _, err := config.Load(ctx, definitions, options); err == nil || strings.Contains(err.Error(), hidden) {
		t.Fatalf("expected sanitized external failure, got %v", err)
	}
	options.External = nil
	options.LookupEnv = func(key string) (string, bool) {
		return "42", key == "GROOT_APP__PROTECTED" || key == "GROOT_APP__LEGACY"
	}
	if _, err := config.Load(ctx, definitions, options); err == nil || !strings.Contains(err.Error(), "multiple environment") {
		t.Fatalf("expected ambiguous alias error, got %v", err)
	}
}

func TestConcurrentReloadAndPinnedSnapshots(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	minimum := config.Int64("min", config.Reloadable(), config.Min(1))
	maximum := config.Int64("max", config.Reloadable(), config.Min(2))
	provider := config.String("provider", config.Default("memory"))
	definitions := config.Group("app", minimum, maximum, provider).Definitions()

	var generation atomic.Int64
	generation.Store(1)
	options := config.Options{Dir: dir, LookupEnv: noEnvironment, External: []config.ExternalProvider{
		config.ExternalFunc(func(context.Context) (map[string]any, error) {
			value := generation.Load()
			return map[string]any{"app.min": value, "app.max": value * 2}, nil
		}),
	}}
	store, err := config.Load(ctx, definitions, options)
	if err != nil {
		t.Fatal(err)
	}
	pinned := store.Pin(ctx)
	var readers sync.WaitGroup
	done := make(chan struct{})
	for range 6 {
		readers.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				snapshot := store.Snapshot()
				if minimum.Get(snapshot)*2 != maximum.Get(snapshot) {
					t.Error("reader saw values from different reloads")
					return
				}
			}
		})
	}
	for i := int64(2); i <= 40; i++ {
		generation.Store(i)
		if err := store.Reload(ctx); err != nil {
			t.Error(err)
			break
		}
	}
	close(done)
	readers.Wait()
	initial, ok := config.FromContext(store.Pin(pinned))
	if !ok || minimum.Get(initial) != 1 || maximum.Get(initial) != 2 {
		t.Fatal("pinned context changed after reload")
	}
	generation.Store(0)
	if err := store.Reload(ctx); err == nil || minimum.Get(store.Snapshot()) != 40 {
		t.Fatalf("invalid reload replaced the previous snapshot: %v", err)
	}
	generation.Store(41)
	writeFile(t, dir, "default.yaml", "app:\n  provider: postgres\n")
	if err := store.Reload(ctx); err == nil || minimum.Get(store.Snapshot()) != 40 || provider.Get(store.Snapshot()) != "memory" {
		t.Fatalf("startup-only change was partially published: %v", err)
	}
}

func TestWatchReportsRejectionThenPublishesValidFile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	key := config.Int("count", config.Default(1), config.Min(1), config.Reloadable())
	store, err := config.Load(ctx, config.Group("sample", key).Definitions(), config.Options{Dir: dir, LookupEnv: noEnvironment})
	if err != nil {
		t.Fatal(err)
	}
	reports := store.Watch(ctx, 5*time.Millisecond)
	writeFile(t, dir, "development.yaml", "sample: {count: 0}\n")
	deadline := time.After(5 * time.Second)
	select {
	case err := <-reports:
		if err == nil || key.Get(store.Snapshot()) != 1 {
			t.Fatalf("watch accepted malformed update: %v", err)
		}
	case <-deadline:
		t.Fatal("watch did not report invalid update")
	}
	writeFile(t, dir, "development.yaml", "sample: {count: 3}\n")
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for key.Get(store.Snapshot()) != 3 {
		select {
		case <-poll.C:
		case <-deadline:
			t.Fatal("watch did not publish corrected file")
		}
	}
	cancel()
	for {
		select {
		case _, ok := <-reports:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("watch did not stop after cancellation")
		}
	}
}

func TestYAMLIntegerBaseAndSecretSafeSyntax(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	count := config.Int64("count")
	store := func() (*config.Store, error) {
		return config.Load(ctx, config.Group("app", count).Definitions(), config.Options{Dir: dir, LookupEnv: noEnvironment})
	}
	for _, test := range []struct {
		yaml string
		want int64
	}{
		{"app: {count: 010}\n", 10},
		{"app: {count: 09}\n", 9},
		{"app: {count: -010}\n", -10},
	} {
		writeFile(t, dir, "default.yaml", test.yaml)
		got, err := store()
		if err != nil || count.Get(got.Snapshot()) != test.want {
			t.Fatalf("loading %q: want %d, got %v", test.yaml, test.want, err)
		}
	}
	for _, yaml := range []string{
		"app: {count: &hidden 100}\n",
		"app: {count: !!int 100}\n",
		"app: {count: 0x100}\n",
		"app: {count: 9223372036854775808}\n",
	} {
		writeFile(t, dir, "default.yaml", yaml)
		if _, err := store(); err == nil {
			t.Fatalf("accepted YAML input %q", yaml)
		}
	}
}
