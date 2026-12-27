package contracts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/contracts"
	scaffold "github.com/techsavvyash/groot/backends/go/generators"
)

func TestHeimdallAccessIncludesStaticCustomMounts(t *testing.T) {
	framework, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	if err := scaffold.New("shipping", "", framework); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("shipping")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"service", "http"} {
		if err := scaffold.GenerateAt(root, kind, "payments/quote"); err != nil {
			t.Fatal(err)
		}
	}
	write := func(file, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "internal/bootstrap", file), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	const runtime = "github.com/techsavvyash/groot/runtimes/go"
	application, err := os.ReadFile(filepath.Join(root, "internal/bootstrap/application.go"))
	if err != nil {
		t.Fatal(err)
	}
	declaration := strings.Replace(string(application), "package bootstrap\n", "package bootstrap\n\nimport auth \""+runtime+"/access/heimdall\"\n", 1)
	declaration = strings.Replace(declaration, "Transports: Transports,", "Transports: Transports, Access: auth.Must(auth.NewWithBackend(auth.Backend{}, auth.Options{})),", 1)
	if declaration == string(application) || !strings.Contains(declaration, "Access: auth.Must") {
		t.Fatal("could not install test access policy")
	}
	write("application.go", declaration)
	const transports = `package bootstrap
import (
 "context"
 "net/http"
 groot "` + runtime + `"
 "` + runtime + `/httpx"
 "` + runtime + `/mcpx"
 "` + runtime + `/transport"
)
var Transports = groot.Transports(httpx.Transport(), mcpx.Transport(),
 transport.Custom("events", mountEvents).WithLifecycle(startEvents),
 transport.Custom("files", func(host transport.Host) error {
  return host.Handle("GET /files/{name}", "operation:shipping/list-files", handler())
 }),
)
func handler() http.Handler { panic("PRIVATE_MOUNT_CANARY") }
func startEvents(context.Context) (func(), error) { panic("PRIVATE_LIFECYCLE_CANARY") }
const statusOperation = "operation:shipping/status"
func mountEvents(host transport.Host) error {
 if err := host.Handle("POST /events", "operation:shipping/publish", handler()); err != nil {
  return err
 }
 return host.Handle("GET /events", statusOperation, handler())
}
`
	write("transports.go", transports)
	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, output)
	}
	operations, err := contracts.HeimdallOperations(root)
	want := []string{"operation:payments/quote", "operation:shipping/list-files", "operation:shipping/publish", "operation:shipping/status"}
	if err != nil || !slices.Equal(operations, want) {
		t.Fatalf("unexpected Heimdall access operations: %v, %v", operations, err)
	}
	for _, invalid := range []struct{ old, new, want string }{
		{`const statusOperation`, `var statusOperation`, "canonical operation ID"},
		{`"operation:shipping/status"`, `"PRIVATE_OPERATION_CANARY"`, "canonical operation ID"},
		{`transport.Custom("events", mountEvents)`, `transport.Custom("events", nil)`, "requires a static mount function"},
		{`return host.Handle("GET /events", statusOperation, handler())`, `return mountEvents(host)`, "direct host.Handle registration"},
		{`return host.Handle("GET /events", statusOperation, handler())`, `return host.Handle("GET /events", statusOperation, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { _ = host.Handle("/other", statusOperation, handler()) }))`, "cannot pass the mount host"},
		{`"GET /events"`, `"GET /healthz"`, "reserved or conflicting custom route"},
	} {
		write("transports.go", strings.Replace(transports, invalid.old, invalid.new, 1))
		operations, err := contracts.HeimdallOperations(root)
		if err == nil || !strings.Contains(err.Error(), invalid.want) || strings.Contains(err.Error(), "PRIVATE_") || len(operations) != 0 {
			t.Fatalf("expected safe access inventory error %q: %v, %v", invalid.want, operations, err)
		}
	}
}
