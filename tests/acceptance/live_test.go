//go:build unix

package acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/internal/live"
)

// Exercise the CLI and both native hosts through their public APIs. The same
// operation has an HTTP route and an MCP tool but a single window of outcomes.
func TestLiveOperationOverlay(t *testing.T) {
	if os.Getenv("GROOT_ACCEPTANCE") != "1" {
		t.Skip("requires native development servers")
	}
	cli := filepath.Join(t.TempDir(), "groot")
	command := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "./cmd/groot")
	command.Dir = "../.."
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build cli: %s, %v", out, err)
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
			run := func(fail bool, args ...string) []byte {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), cli, args...)
				cmd.Dir, cmd.Env = dir, env
				var out, logs bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &logs
				err := cmd.Run()
				if strings.Contains(out.String()+logs.String(), profileCanary) {
					t.Fatal("private value in CLI output")
				}
				if fail != (err != nil) {
					t.Fatalf("groot %v: %v %s", args, err, logs.Bytes())
				}
				return out.Bytes()
			}
			run(false, "new", "shipping", "--lang", lang)
			dir = filepath.Join(dir, "shipping")
			for _, kind := range []string{"service", "http", "mcp"} {
				run(false, "generate", kind, "shipping/quote")
			}
			file, find, replacement := "internal/shipping/app/quote.go", "return value, ctx.Err()", `if value != "parcel" { return "", context.Canceled }; return value, ctx.Err()`
			if lang == "typescript" {
				file, find, replacement = "src/modules/shipping/app/quote.ts", "Effect.succeed(value)", `(value === "parcel" ? Effect.succeed(value) : Effect.die(new Error("failure")))`
			}
			file = filepath.Join(dir, file)
			data, err := os.ReadFile(file)
			if err != nil || !bytes.Contains(data, []byte(find)) {
				t.Fatalf("update live probe: %v", err)
			}
			if err := os.WriteFile(file, bytes.Replace(data, []byte(find), []byte(replacement), 1), 0644); err != nil {
				t.Fatal(err)
			}
			run(false, "wire")
			t.Run("stdio", func(t *testing.T) {
				checkStdio(t, cli, dir, env)
			})
			args := []string{"inspect", "service", "shipping/quote", "--live", "--json"}
			run(true, args...)
			static := run(false, "inspect", "--full", "--json")
			var model map[string]any
			decoder := json.NewDecoder(bytes.NewReader(static))
			decoder.UseNumber()
			if err := decoder.Decode(&model); err != nil {
				t.Fatal(err)
			}
			fingerprint, err := live.Fingerprint(model)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, ".groot", "tmp", "live.json")
			t.Run("active", func(t *testing.T) {
				base := startProfile(t, dir, []string{cli, "dev"}, env)
				if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
					run(true, "clean")
				}
				client := http.Client{Timeout: 6 * time.Second}
				post := func(body string) int {
					t.Helper()
					resp, err := client.Post(base+"/v1/shipping/quote", "application/json", strings.NewReader(body))
					if err != nil {
						t.Fatal(err)
					}
					defer resp.Body.Close()
					received, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
					if err != nil || bytes.Contains(received, []byte(profileCanary)) {
						t.Fatalf("unexpected or private HTTP output: %v", err)
					}
					return resp.StatusCode
				}
				if post(`{"value":"parcel"}`) != 200 {
					t.Fatal("HTTP quote failed")
				}
				if status := post(`{"value":123}`); status < 400 || status >= 500 {
					t.Fatalf("expected invalid input rejection: %d", status)
				}
				if status := post(`{"value":"` + profileCanary + `"}`); status < 500 {
					t.Fatalf("expected failure: %d", status)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				sdk := mcp.NewClient(&mcp.Implementation{Name: "operation-summary", Version: "1"}, nil)
				session, err := sdk.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + "/mcp"}, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer session.Close()
				call, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "shipping_quote", Arguments: map[string]string{"value": "parcel"}})
				if err != nil || call.IsError {
					t.Fatalf("MCP quote failed: %v", err)
				}
				// Known invalid input belongs to the declared operation. A client-
				// supplied tool name must never create a new metric label or row.
				for _, params := range []*mcp.CallToolParams{
					{Name: "shipping_quote", Arguments: map[string]int{"value": 123}},
					{Name: profileCanary, Arguments: map[string]string{"value": profileCanary}},
				} {
					result, err := session.CallTool(ctx, params)
					if err == nil && (result == nil || !result.IsError) {
						t.Fatal("MCP accepted an invalid call")
					}
				}
				type summary struct {
					ID                                                                 string
					Requests, Success, Failed, Rejected                                int
					SuccessRate, RequestsPerMinute, P50Seconds, P95Seconds, P99Seconds float64
					Errors                                                             []struct {
						Code  string
						Count int
					}
				}
				deadline := time.Now().Add(12 * time.Second)
				for {
					data, _ := os.ReadFile(path)
					if bytes.Contains(data, []byte(profileCanary)) || bytes.Contains(data, []byte("parcel")) {
						t.Fatal("request data in live summary")
					}
					var snapshot struct{ Operations []summary }
					if json.Unmarshal(data, &snapshot) == nil && len(snapshot.Operations) == 1 && snapshot.Operations[0].Requests >= 5 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("missing outcomes in bounded live data after five known operations: %s", data)
					}
					time.Sleep(100 * time.Millisecond)
				}
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm()&0077 != 0 {
					t.Fatal("summary must be private")
				}
				var report struct {
					Live      summary
					IRVersion string `json:"irVersion"`
					IRSHA256  string `json:"irSha256"`
				}
				if err := json.Unmarshal(run(false, args...), &report); err != nil {
					t.Fatal(err)
				}
				if report.IRVersion != "2.0" || report.IRSHA256 != fingerprint {
					t.Fatalf("live model fingerprint mismatch: %+v", report)
				}
				r := report.Live
				if r.ID != "operation:shipping/quote" || r.Requests != 5 || r.Success != 2 || r.Rejected != 2 || r.Failed != 1 || r.SuccessRate != 0.4 || r.RequestsPerMinute != 5 || r.P50Seconds < 0 || r.P95Seconds < r.P50Seconds || r.P99Seconds < r.P95Seconds || len(r.Errors) == 0 {
					t.Fatalf("incorrect live aggregate: %+v", r)
				}
				if !bytes.Equal(static, run(false, "inspect", "--full", "--json")) {
					t.Fatal("live state entered static IR")
				}
			})
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var stale map[string]any
			if err := json.Unmarshal(data, &stale); err != nil {
				t.Fatal(err)
			}
			stale["irSha256"] = strings.Repeat("0", 64)
			data, err = json.Marshal(stale)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			run(true, args...)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{`{"version":1,"raw":"` + profileCanary + `"}`, `{"version":1,"project":"shipping","generatedAt":"2000-01-01T00:00:00Z","windowSeconds":60,"operations":[]}`} {
				if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
					t.Fatal(err)
				}
				run(true, args...)
			}
		})
	}
}

func checkStdio(t *testing.T, cli, dir string, env []string) {
	t.Helper()
	// Any HTTP bind or accidental npm / Wire stdout breaks this session.
	flags := append(append([]string{}, env...), "GROOT_ADDR=invalid", "GROOT_MCP_STDIO=1", "GROOT_HTTP_ENABLED=true")
	report := exec.CommandContext(t.Context(), cli, "routes", "--env", "test", "--json")
	report.Dir, report.Env = dir, flags
	data, err := report.CombinedOutput()
	if err != nil || string(bytes.TrimSpace(data)) != "[]" {
		t.Fatalf("stdio still advertised HTTP: %v %s", err, data)
	}
	for _, action := range []string{"run", "dev"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
			defer cancel()
			arguments, childEnv := []string{action}, flags
			if action == "run" {
				arguments = append(arguments, "--transport=mcp", "--mcp-mode=stdio")
				childEnv = append(append([]string{}, flags...), "GROOT_MCP_STDIO=false", "GROOT_MCP_ENABLED=false")
			}
			command := exec.CommandContext(ctx, cli, arguments...)
			command.Dir, command.Env, command.Stderr = dir, childEnv, os.Stderr
			sdk := mcp.NewClient(&mcp.Implementation{Name: "groot-stdio", Version: "1"}, nil)
			session, err := sdk.Connect(ctx, &mcp.CommandTransport{Command: command}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			list, err := session.ListTools(ctx, nil)
			if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "shipping_quote" {
				t.Fatalf("stdio discovery: %v, %v", list, err)
			}
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "shipping_quote", Arguments: map[string]string{"value": "parcel"}})
			if err != nil || result.IsError {
				t.Fatalf("stdio invocation: %+v, %v", result, err)
			}
			output, err := json.Marshal(result)
			if err != nil || !bytes.Contains(output, []byte("parcel")) {
				t.Fatalf("wrong stdio result: %s %v", output, err)
			}
			if err := session.Close(); err != nil || command.ProcessState == nil || !command.ProcessState.Success() {
				t.Fatalf("unclean stdio shutdown: %v, %v", command.ProcessState, err)
			}
		})
	}
}
