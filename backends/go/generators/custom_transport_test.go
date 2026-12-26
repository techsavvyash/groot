package scaffold

import (
	"bytes"
	"context"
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

	"github.com/techsavvyash/groot/backends/go/declarations"
)

func TestCustomTransportMountAndLifecycle(t *testing.T) {
	if testing.Short() || runtime.GOOS == "windows" {
		t.Skip("starts a native service and signals Unix shutdown")
	}
	root, err := filepath.Abs("../../..")
	must(t, err)
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	must(t, New("shipping", "", root))
	t.Chdir("shipping")
	must(t, os.WriteFile("internal/bootstrap/transports.go", []byte(`package bootstrap
import (
 "context"
 "net/http"
 "os"
 groot "`+runtimeModule+`"
 "`+runtimeModule+`/transport"
)
var Transports=groot.Transports(transport.Custom("events", mountEvents).WithLifecycle(startEvents))
func mountEvents(host transport.Host) error {
 return host.Handle("GET /external-events","operation:shipping/events",http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){
  _,_=w.Write([]byte("events-ready"))
 }))
}
func startEvents(_ context.Context)(func(),error){
 file:=os.Getenv("GROOT_TEST_CUSTOM_LOG")
 if err:=os.WriteFile(file,[]byte("start\n"),0600);err!=nil{return nil,err}
 return func(){_=os.WriteFile(file,[]byte("start\nstop\n"),0600)},nil
}
`), 0644))
	app, err := declarations.ReadApplication(".")
	must(t, err)
	if !app.Explicit || strings.Join(app.Hosts, ",") != "events" {
		t.Fatalf("custom transport not declared: %+v", app)
	}
	must(t, Injector(".", true))
	for _, args := range [][]string{{"tool", "wire", "gen", "-generate_command=go tool wire", "./cmd/service"}, {"build", "-o", "service", "./cmd/service"}} {
		if output, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, output)
		}
	}
	current, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := current.Addr().String()
	must(t, current.Close())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	eventLog := filepath.Join(t.TempDir(), "events")
	t.Setenv("GROOT_TEST_CUSTOM_LOG", eventLog)
	t.Setenv("GROOT_HTTP_ENABLED", "false")
	t.Setenv("GROOT_MCP_ENABLED", "false")
	t.Setenv("GROOT_MCP_STDIO", "false")
	t.Setenv("GROOT_ADDR", addr)
	cmd := exec.CommandContext(ctx, "./service")
	var logs bytes.Buffer
	cmd.Stderr = &logs
	must(t, cmd.Start())
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	client := &http.Client{Timeout: time.Second}
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		response, err := client.Get("http://" + addr + "/external-events")
		if err == nil {
			body, _ := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if response.StatusCode != 200 || string(body) != "events-ready" {
				t.Fatalf("plugin route: %d %s", response.StatusCode, body)
			}
			break
		}
		select {
		case err := <-exited:
			t.Fatalf("runtime exited before plugin route: %v %s", err, logs.String())
		case <-ctx.Done():
			t.Fatal("plugin route never listened")
		case <-poll.C:
		}
	}
	must(t, cmd.Process.Signal(syscall.SIGTERM))
	if err := <-exited; err != nil {
		t.Fatalf("graceful termination failed: %v %s", err, logs.String())
	}
	lifecycle, err := os.ReadFile(eventLog)
	must(t, err)
	if string(lifecycle) != "start\nstop\n" {
		t.Fatalf("custom lifecycle not cleaned up: %q", lifecycle)
	}
}
