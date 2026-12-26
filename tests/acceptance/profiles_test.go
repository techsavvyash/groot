//go:build unix

package acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A profile controls exposed transports without changing the service or rebuilding.
func TestCompiledTransportProfiles(t *testing.T) {
	if os.Getenv("GROOT_ACCEPTANCE") != "1" {
		t.Skip("set GROOT_ACCEPTANCE=1 for real generated apps and compiled transports")
	}
	dir := t.TempDir()
	cli := filepath.Join(dir, "groot")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "./cmd/groot")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("CLI: %v\n%s", err, out)
	}
	env := []string{}
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "GROOT_") && !strings.HasPrefix(item, "GOWORK=") {
			env = append(env, item)
		}
	}
	env = append(env, "GOWORK=off")
	for _, lang := range []string{"go", "typescript"} {
		t.Run(lang, func(t *testing.T) {
			root := t.TempDir()
			run := func(args ...string) {
				t.Helper()
				c := exec.CommandContext(t.Context(), cli, args...)
				c.Dir, c.Env = root, env
				if out, err := c.CombinedOutput(); err != nil {
					t.Fatalf("groot %s: %v\n%s", strings.Join(args, " "), err, out)
				}
			}
			run("new", "shipping", "--lang", lang)
			root = filepath.Join(root, "shipping")
			for _, target := range []string{"service", "http", "mcp"} {
				run("generate", target, "shipping/quote")
			}
			const goSettings = "package feature\nimport c \"github.com/techsavvyash/groot/runtimes/go/config\"\nvar Config = c.Group(\"shipping\", c.Secret(\"key\", c.Required()))\n"
			const tsSettings = "import { Config } from \"@groot/typescript-runtime\"\nexport const Settings = Config.group(\"shipping\", { key: Config.secret(\"key\", { required: true }) })\n"
			path, source := "internal/shipping/config.go", goSettings
			binary := []string{filepath.Join(root, "service")}
			if lang == "typescript" {
				path, source = "src/modules/shipping/config.ts", tsSettings
				binary = []string{"node", "dist/index.js"}
			}
			if err := os.WriteFile(filepath.Join(root, path), []byte(source), 0644); err != nil {
				t.Fatal(err)
			}
			run("wire")
			// Native checks and compilation must remain possible without live credentials.
			run("check")
			run("build")
			t.Run("reject missing required key", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, binary[0], binary[1:]...)
				cmd.Dir, cmd.Env = root, append(env, "GROOT_ADDR=127.0.0.1:0")
				output, err := cmd.CombinedOutput()
				if ctx.Err() != nil || err == nil || !bytes.Contains(output, []byte("shipping.key")) {
					t.Fatalf("expected startup failure naming shipping.key: %s %v", output, err)
				}
			})
			for _, profile := range []struct {
				name            string
				http, mcp, prod bool
			}{
				{"http-only", true, false, false},
				{"mcp-only", false, true, false},
				{"both", true, true, false},
				{"production", true, true, true},
			} {
				t.Run(profile.name, func(t *testing.T) {
					manifest := fmt.Sprintf("version: 1\nname: shipping\nlanguage: %s\ntransports:\n  http: { enabled: %t }\n  mcp: { enabled: %t }\n", lang, profile.http, profile.mcp)
					if err := os.WriteFile(filepath.Join(root, "groot.yaml"), []byte(manifest), 0644); err != nil {
						t.Fatal(err)
					}
					runtimeEnv := append([]string{}, env...)
					if profile.prod {
						runtimeEnv = append(runtimeEnv, "GROOT_ENV=production")
					}
					url := startProfile(t, root, binary, runtimeEnv)
					verifyProfile(t, url, profile.http, profile.mcp, !profile.prod && profile.http)
				})
			}
		})
	}
}

const profileCanary = "GROOT_TEST_PROFILE_CANARY_E1F89"

func startProfile(t *testing.T, root string, args, env []string, checks ...func(string)) string {
	t.Helper()
	s, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := s.Addr().String()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Env = root, append(env, "GROOT_ADDR="+addr, "GROOT_SHIPPING__KEY="+profileCanary)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			t.Error("host failed to drain after SIGTERM")
		}
		if strings.Contains(logs.String(), profileCanary) {
			t.Fatal("host leaked secret")
		}
		for _, check := range checks {
			check(logs.String())
		}
		if waitErr != nil {
			t.Errorf("host exit: %v\n%s", waitErr, logs.String())
		}
	})
	client := &http.Client{Timeout: time.Second}
	base := "http://" + addr
	startup := 15 * time.Second
	if len(args) > 1 && args[1] == "dev" {
		startup = 120 * time.Second
	}
	timeout := time.After(startup)
	for {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return base
			}
		}
		select {
		case <-done:
			t.Fatal("exit before health check")
		case <-timeout:
			t.Fatal("host did not become healthy")
		case <-time.After(80 * time.Millisecond):
		}
	}
}

func verifyProfile(t *testing.T, url string, httpEnabled, mcpEnabled, docs bool) {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	request := func(method, path, body string, enabled bool) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(profileCanary)) {
			t.Fatal("response leaked secret")
		}
		if (enabled && resp.StatusCode != 200) || (!enabled && resp.StatusCode != 404) {
			t.Fatalf("%s %s enabled=%t returned %s", method, path, enabled, resp.Status)
		}
		return b
	}
	const quote = "/v1/shipping/quote"
	schema := request("GET", "/openapi.json", "", docs)
	if docs {
		var doc struct{ Paths map[string]json.RawMessage }
		if err := json.Unmarshal(schema, &doc); err != nil || len(doc.Paths) != 1 || doc.Paths[quote] == nil {
			t.Fatal("expected exactly one business endpoint in OpenAPI")
		}
	} else {
		request("GET", "/docs", "", false)
	}
	reply := request("POST", quote, `{"value":"parcel"}`, httpEnabled)
	if httpEnabled && !bytes.Contains(reply, []byte("parcel")) {
		t.Fatal("wrong HTTP result")
	}
	if !mcpEnabled {
		request("POST", "/mcp", `{}`, false)
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	sdk := mcp.NewClient(&mcp.Implementation{Name: "profiles", Version: "1"}, nil)
	session, err := sdk.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "shipping_quote" {
		t.Fatalf("unexpected discovery: %v", err)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "shipping_quote", Arguments: map[string]string{"value": "parcel"}})
	if err != nil || result.IsError {
		t.Fatalf("tool failure: %v", err)
	}
	data, err := json.Marshal(result)
	if err != nil || !bytes.Contains(data, []byte("parcel")) || bytes.Contains(data, []byte(profileCanary)) {
		t.Fatal("unexpected tool response")
	}
}
