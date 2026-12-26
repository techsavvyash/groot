//go:build unix

// Run with GROOT_ACCEPTANCE=1 go test -count=1 -timeout 5m -v ./tests/acceptance
package acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/techsavvyash/groot/internal/ir"
)

// This installs npm dependencies and runs a real Node service outside the workspace.
func TestTypeScriptCLI(t *testing.T) {
	if os.Getenv("GROOT_ACCEPTANCE") != "1" {
		t.Skip("set GROOT_ACCEPTANCE=1 to install and run the generated TypeScript app")
	}
	t.Setenv("GROOT_ENV", "development")
	t.Setenv("GROOT_MCP_STDIO", "false")
	dir := t.TempDir()
	cli := filepath.Join(dir, "groot")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "./cmd/groot")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), cli, args...)
		cmd.Dir = dir
		return cmd
	}
	run := func(args ...string) []byte {
		t.Helper()
		cmd := command(args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("groot %v: %v\n%s%s", args, err, out, stderr.String())
		}
		return out
	}
	run("new", "--lang", "typescript", "shipping")
	dir = filepath.Join(dir, "shipping")
	for _, kind := range []string{"service", "http", "mcp"} {
		run("generate", kind, "shipping/quote")
	}
	raw := run("inspect", "--json")
	var app ir.Application
	if err := json.Unmarshal(raw, &app); err != nil {
		t.Fatalf("inspect: %v\n%s", err, raw)
	}
	if err := app.Validate(); err != nil {
		t.Fatalf("invalid IR: %v\n%s", err, raw)
	}
	if app.Language != "typescript" || len(app.Modules) != 1 ||
		app.Modules[0].ID != "module:shipping" || len(app.Modules[0].Providers) != 1 {
		t.Fatalf("expected one shipping provider in TypeScript IR, got %s", raw)
	}
	run("check")
	run("build")

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GROOT_ADDR", addr)
	cmd := command("run")
	// Isolate child processes so a failed startup cannot leave a listener behind.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	defer func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			t.Error("groot run did not stop after SIGTERM")
		}
		if t.Failed() {
			t.Logf("groot run: %v\n%s", waitErr, logs.String())
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	url := "http://" + addr
	client := &http.Client{Timeout: 3 * time.Second}
	for {
		resp, err := client.Get(url + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("health: %s", resp.Status)
			}
			break
		}
		select {
		case <-done:
			t.Fatal("groot run exited before startup")
		case <-ctx.Done():
			t.Fatal("waiting for health:", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}

	const route = "/v1/shipping/quote"
	resp, err := client.Get(url + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		OpenAPI string
		Paths   map[string]map[string]json.RawMessage
	}
	err = json.NewDecoder(resp.Body).Decode(&spec)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || spec.OpenAPI == "" || spec.Paths[route]["post"] == nil {
		t.Fatalf("missing POST %s in OpenAPI: %s %v", route, resp.Status, err)
	}
	resp, err = client.Post(url+route, "application/json", strings.NewReader(`{"value":"parcel"}`))
	if err != nil {
		t.Fatal(err)
	}
	var reply struct{ Result string }
	err = json.NewDecoder(resp.Body).Decode(&reply)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || reply.Result != "parcel" {
		t.Fatalf("HTTP quote: %s %+v %v", resp.Status, reply, err)
	}

	sdk := mcp.NewClient(&mcp.Implementation{Name: "groot-acceptance", Version: "1.0.0"}, nil)
	session, err := sdk.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	const tool = "shipping_quote"
	found := false
	for _, candidate := range tools.Tools {
		if candidate.Name == tool {
			found = true
		}
	}
	if !found {
		t.Fatalf("%s missing from tools/list", tool)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]string{"value": "parcel"}})
	if err != nil {
		t.Fatal(err)
	}
	fields, _ := result.StructuredContent.(map[string]any)
	if result.StructuredContent == nil && len(result.Content) == 1 {
		if text, ok := result.Content[0].(*mcp.TextContent); ok {
			if err := json.Unmarshal([]byte(text.Text), &fields); err != nil {
				t.Fatalf("MCP returned invalid JSON: %q", text.Text)
			}
		}
	}
	if result.IsError || fields["result"] != reply.Result {
		t.Fatalf("MCP quote differs from HTTP: %+v", result)
	}
}
