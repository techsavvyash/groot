//go:build unix

package acceptance_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// One module contains a shared service, two private-to-transport services and
// a service that nobody calls. Pruning a whole module would fail this test.
func TestAcquireOnlyReachableProviders(t *testing.T) {
	if os.Getenv("GROOT_ACCEPTANCE") != "1" {
		t.Skip("requires two real native builds")
	}
	cli := filepath.Join(t.TempDir(), "groot")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "./cmd/groot")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %s %v", out, err)
	}
	var env []string
	for _, pair := range os.Environ() {
		if !strings.HasPrefix(pair, "GROOT_") && !strings.HasPrefix(pair, "GOWORK=") {
			env = append(env, pair)
		}
	}
	env = append(env, "GOWORK=off")
	for _, lang := range []string{"go", "typescript"} {
		t.Run(lang, func(t *testing.T) {
			dir := t.TempDir()
			run := func(args ...string) {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), cli, args...)
				cmd.Dir, cmd.Env = dir, env
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("groot %v: %s %v", args, out, err)
				}
			}
			run("new", "shipping", "--lang", lang)
			dir = filepath.Join(dir, "shipping")
			names := []string{"quote", "estimate", "compare", "archive"}
			for _, name := range names {
				run("generate", "service", "shipping/"+name)
			}
			for _, pair := range [][2]string{{"http", "quote"}, {"mcp", "quote"}, {"mcp", "compare"}, {"http", "estimate"}} {
				run("generate", pair[0], "shipping/"+pair[1])
			}
			binary := []string{filepath.Join(dir, "service")}
			if lang == "typescript" {
				binary = []string{"node", "dist/index.js"}
			}
			for _, name := range names {
				symbol := strings.ToUpper(name[:1]) + name[1:]
				location := filepath.Join(dir, "internal", "shipping", "app", name+".go")
				find := "return &" + symbol + "{}"
				replace := `println("GROOT_ACQUIRE_` + name + `"); ` + find
				if lang == "typescript" {
					location = filepath.Join(dir, "src", "modules", "shipping", "app", name+".ts")
					find = "Effect.succeed({ execute: (value: string) => Effect.succeed(value) })"
					replace = `Effect.sync(() => { console.error("GROOT_ACQUIRE_` + name + `"); return { execute: (value: string) => Effect.succeed(value) } })`
				}
				source, err := os.ReadFile(location)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Count(string(source), find) != 1 {
					t.Fatalf("update constructor probe for %s", location)
				}
				if err := os.WriteFile(location, []byte(strings.Replace(string(source), find, replace, 1)), 0644); err != nil {
					t.Fatal(err)
				}
			}
			run("wire")
			run("build")
			for _, profile := range []struct{ http, mcp bool }{{true, false}, {false, true}, {true, true}} {
				t.Run(fmt.Sprintf("http=%v/mcp=%v", profile.http, profile.mcp), func(t *testing.T) {
					hostEnv := append([]string{}, env...)
					hostEnv = append(hostEnv, "GROOT_HTTP_ENABLED="+strconv.FormatBool(profile.http), "GROOT_MCP_ENABLED="+strconv.FormatBool(profile.mcp))
					startProfile(t, dir, binary, hostEnv, func(logs string) {
						for _, name := range names {
							want := 0
							if name == "quote" || name == "estimate" && profile.http || name == "compare" && profile.mcp {
								want = 1
							}
							if got := strings.Count(logs, "GROOT_ACQUIRE_"+name); got != want {
								t.Errorf("acquisitions of %s: got %d, want %d", name, got, want)
							}
						}
					})
				})
			}
		})
	}
}
