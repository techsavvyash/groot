//go:build unix

package acceptance_test

import (
	"bytes"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestGeneratedGoTelemetryBootstrap(t *testing.T) {
	if os.Getenv("GROOT_ACCEPTANCE") != "1" {
		t.Skip("requires a generated native server")
	}
	root := t.TempDir()
	cli := filepath.Join(root, "groot")
	var env []string
	for _, pair := range os.Environ() {
		if !strings.HasPrefix(pair, "GROOT_") && !strings.HasPrefix(pair, "GOWORK=") {
			env = append(env, pair)
		}
	}
	env = append(env, "GOWORK=off")
	run := func(dir, name string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), name, args...)
		cmd.Dir, cmd.Env = dir, env
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", filepath.Base(name), args, err, output)
		}
	}
	run("../..", "go", "build", "-o", cli, "./cmd/groot")
	run(root, cli, "new", "shipping", "--lang", "go")
	work := filepath.Join(root, "shipping")
	run(work, cli, "generate", "service", "shipping/quote")
	run(work, cli, "generate", "http", "shipping/quote")
	fixture, err := os.ReadFile("testdata/go_telemetry.txt")
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	edit := func(name, before, after string) {
		t.Helper()
		source, err := os.ReadFile(filepath.Join(work, name))
		if err != nil || !bytes.Contains(source, []byte(before)) {
			t.Fatalf("generated source missing insertion point %q in %s: %v", before, name, err)
		}
		write(name, []byte(strings.Replace(string(source), before, after, 1)))
	}
	write("internal/bootstrap/telemetry.go", fixture)
	edit("internal/bootstrap/application.go", "groot.Application{", "groot.Application{\n Telemetry: testTelemetry,")
	handler := "internal/shipping/adapters/inbound/httpapi/quote.go"
	edit(handler, "\"context\"", "\"context\"\n\"os\"\n\"path/filepath\"\n\"time\"")
	edit(handler, "result, err := service.Execute(ctx, input.Body.Value)", `
  probe := os.Getenv("GROOT_TEST_OTEL_PROBE")
  _ = os.WriteFile(filepath.Join(probe,"inflight"),[]byte("1"),0600)
  time.Sleep(400*time.Millisecond)
  _, err := service.Execute(ctx,"retry")
  if err != nil {
    result, retryErr := service.Execute(ctx,input.Body.Value)
    _ = os.WriteFile(filepath.Join(probe,"committed"),[]byte(result),0600)
    output := new(QuoteOutput)
    output.Body.Result = result
    return output,retryErr
  }
  var result string
`)
	edit("internal/shipping/app/quote.go", "return value, ctx.Err()", "if value == \"retry\" { return \"\", context.Canceled }\n return value, ctx.Err()")
	run(work, "go", "mod", "tidy")
	run(work, cli, "wire")
	run(work, cli, "check")
	run(work, cli, "openapi")
	binary := filepath.Join(root, "service")
	run(work, "go", "build", "-o", binary, "./cmd/service")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	cmd := exec.Command(binary)
	cmd.Dir, cmd.Env = work, append(env, "GROOT_ADDR="+address, "GROOT_TEST_OTEL_PROBE="+root)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	waitProbe := func(probe func() bool) {
		t.Helper()
		for deadline := time.After(8 * time.Second); ; {
			if probe() {
				return
			}
			select {
			case <-deadline:
				t.Fatal("timed out waiting for generated service")
			case <-time.After(15 * time.Millisecond):
			}
		}
	}
	client := &http.Client{Timeout: 4 * time.Second}
	base := "http://" + address
	waitProbe(func() bool {
		response, err := client.Get(base + "/healthz")
		if err != nil {
			return false
		}
		_ = response.Body.Close()
		return response.StatusCode == 200
	})
	status := make(chan int, 1)
	go func() {
		response, err := client.Post(base+"/v1/shipping/quote", "application/json", strings.NewReader(`{"value":"written"}`))
		if err != nil {
			status <- 0
			return
		}
		_ = response.Body.Close()
		status <- response.StatusCode
	}()
	waitProbe(func() bool { _, err := os.Stat(filepath.Join(root, "inflight")); return err == nil })
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown failed: %v\n%s", err, &logs)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("generated service did not drain")
	}
	if code := <-status; code != 200 {
		t.Fatalf("active write did not finish: %d", code)
	}
	for name, expected := range map[string]string{"committed": "written", "spans": "1"} {
		content, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(content) != expected {
			t.Errorf("%s = %q, expected %q (%v)", name, content, expected, err)
		}
	}
}
