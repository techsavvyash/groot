package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestServiceLifecycle exercises the installed command line from outside the
// framework module. Only the application under the temporary directory changes.
func TestServiceLifecycle(t *testing.T) {
	if testing.Short() || runtime.GOOS == "windows" {
		t.Skip("builds a fresh module and signals a Unix subprocess")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GROOT_ENV", "development")
	// A regression that starts a stale service must exit rather than hang
	// this test. Require the specific gate error as well as a nonzero exit.
	t.Setenv("GROOT_ADDR", "invalid-address")
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cli := filepath.Join(dir, "groot")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "./cmd/groot")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}

	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), cli, args...)
		cmd.Dir = dir
		return cmd
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := command(args...).CombinedOutput()
		if err != nil {
			t.Fatalf("groot %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	reject := func(rule string, args ...string) {
		t.Helper()
		var stderr bytes.Buffer
		cmd := command(args...)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Fatalf("groot %v: wanted exit 1, got %v\n%s%s", args, err, out, stderr.String())
		}
		if args[0] == "check" {
			var issues []struct{ Rule string }
			if err := json.Unmarshal(out, &issues); err != nil || len(issues) != 1 || issues[0].Rule != rule {
				t.Fatalf("expected JSON diagnostic %s, got %s\n%s", rule, out, stderr.String())
			}
		} else if !strings.Contains(stderr.String(), rule) {
			t.Fatalf("groot %v: expected %s, got %s", args, rule, stderr.String())
		}
	}

	run("new", "--framework", root, "--module", "example.org/delivery", "shipping")
	dir = filepath.Join(dir, "shipping")
	for _, kind := range []string{"service", "http", "mcp"} {
		run("generate", kind, "shipping/quote")
	}
	// Both the generated injector input and Wire output can drift independently.
	reject("GRT201", "check", "--json")
	run("wire")
	if got := run("check", "--json"); got != "[]" {
		t.Fatalf("unexpected diagnostics %s", got)
	}

	generated := filepath.Join(dir, "cmd/service/wire_gen.go")
	original, err := os.ReadFile(generated)
	if err != nil {
		t.Fatal(err)
	}
	stale := append(bytes.Clone(original), []byte("\n// unintended manual edit\n")...)
	if err := os.WriteFile(generated, stale, 0644); err != nil {
		t.Fatal(err)
	}
	reject("GRT201", "check", "--json")
	reject("GRT201", "run")
	reject("GRT201", "build")
	if data, err := os.ReadFile(generated); err != nil || !bytes.Equal(data, stale) {
		t.Fatalf("a read-only gate changed the generated file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "service")); !os.IsNotExist(err) {
		t.Fatalf("unexpected build artifact: %v", err)
	}

	reject("GRT201", "wire")
	reject("GRT201", "dev")
	if data, err := os.ReadFile(generated); err != nil || !bytes.Equal(data, stale) {
		t.Fatalf("Wire overwrote a manually edited file: %v", err)
	}
	if err := os.WriteFile(generated, original, 0644); err != nil {
		t.Fatal(err)
	}

	injector := filepath.Join(dir, "cmd/service/wire.go")
	input, err := os.ReadFile(injector)
	if err != nil {
		t.Fatal(err)
	}
	editedInput := append(bytes.Clone(input), []byte("\n// manual injector edit\n")...)
	if err := os.WriteFile(injector, editedInput, 0644); err != nil {
		t.Fatal(err)
	}
	reject("GRT201", "wire")
	if got, err := os.ReadFile(injector); err != nil || !bytes.Equal(got, editedInput) {
		t.Fatalf("Wire overwrote a manually edited injector: %v", err)
	}
	if err := os.WriteFile(injector, input, 0644); err != nil {
		t.Fatal(err)
	}

	// Dev should start once the owned generated file is restored.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GROOT_ADDR", addr)
	exerciseServer(t, command("dev"), "http://"+addr)
	if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		conn.Close()
		t.Fatal("service still listening after CLI shutdown")
	}
	if data, err := os.ReadFile(generated); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("dev changed valid generated wiring: %v", err)
	}

	// A valid dependency graph with an invalid import must still be blocked.
	if err := os.WriteFile(filepath.Join(dir, "internal/shipping/app/leak.go"), []byte("package app\nimport _ \"net/http\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GROOT_ADDR", "invalid-address")
	reject("GRT101", "check", "--json")
	for _, mode := range []string{"dev", "run", "build"} {
		reject("GRT101", mode)
	}
}

func exerciseServer(t *testing.T, cmd *exec.Cmd, url string) {
	t.Helper()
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
		// Signal only the CLI. The service relies on the CLI to forward it.
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
		select {
		case <-done:
			if waitErr != nil {
				t.Errorf("dev: %v\n%s", waitErr, logs.String())
			}
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Error("dev did not exit after SIGTERM")
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 3 * time.Second}
	for {
		resp, err := client.Get(url + "/healthz")
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 256))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
			// The dev proxy reserves the socket before building its first revision.
			if readErr != nil || resp.StatusCode != http.StatusServiceUnavailable ||
				strings.TrimSpace(string(body)) != "Development revision is preparing" {
				t.Fatalf("health: %s", resp.Status)
			}
		}
		select {
		case <-done:
			t.Fatalf("dev exited before startup: %v\n%s", waitErr, logs.String())
		case <-ctx.Done():
			t.Fatalf("waiting for dev: %v, last request error: %v", ctx.Err(), err)
		case <-time.After(50 * time.Millisecond):
		}
	}

	resp, err := client.Post(url+"/v1/shipping/quote", "application/json", strings.NewReader(`{"value":"parcel"}`))
	if err != nil {
		t.Fatal(err)
	}
	var reply struct{ Result string }
	err = json.NewDecoder(resp.Body).Decode(&reply)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || reply.Result != "parcel" {
		t.Fatalf("HTTP quote: %s %+v %v", resp.Status, reply, err)
	}

	sdk := mcp.NewClient(&mcp.Implementation{Name: "cli-test", Version: "1.0.0"}, nil)
	session, err := sdk.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "shipping_quote", Arguments: map[string]string{"value": "package"}})
	if err != nil {
		t.Fatal(err)
	}
	fields, ok := result.StructuredContent.(map[string]any)
	if result.IsError || !ok || fields["result"] != "package" {
		t.Fatalf("MCP quote: %+v", result)
	}
}
