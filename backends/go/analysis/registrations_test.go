package check

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Use the framework's pinned SDKs to cover generics, aliases, HTTP constants
// and native method calls without maintaining mock copies of SDK APIs.
func TestNativeRegistrations(t *testing.T) {
	dir := fixture(t, map[string]string{
		"internal/alpha/adapters/inbound/routes.go": `package inbound
import (
	h "github.com/danielgtaylor/huma/v2"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
)
func Register(api h.API, server *sdk.Server) {
	const prefix="/v1/"
	h.Register[struct{},struct{}](api,h.Operation{OperationID:"show",Method:http.MethodGet,Path:prefix+"item"},nil)
	sdk.AddTool[struct{},struct{}](server,&sdk.Tool{Name:"show"},nil)
}`,
		"internal/beta/adapters/inbound/routes.go": `package inbound
import (
	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)
type Handler struct{}
func (*Handler) Register(router huma.API, other *mcp.Server) {
	huma.Register[struct{},struct{}](router,huma.Operation{OperationID:"show",Method:"POST",Path:"/v1/item"},nil)
	huma.Get[struct{},struct{}](router,"/v1/item",nil)
	other.AddTool(&mcp.Tool{Name:"show"},nil)
}`,
		"internal/beta/adapters/inbound/separate.go": `package inbound
import (
	h "github.com/danielgtaylor/huma/v2"
	m "github.com/modelcontextprotocol/go-sdk/mcp"
)
func separate(a,b h.API,one,two *m.Server, path string) {
	h.Get[struct{},struct{}](a,"/v1/item",nil)
	h.Get[struct{},struct{}](b,"/v1/item",nil)
	for i:=0;i<2;i++ {
		h.Get[struct{},struct{}](a,path,nil)
		h.Get[struct{},struct{}](a,path,nil)
	}
	one.AddTool(&m.Tool{Name:"show"},nil)
	two.AddTool(&m.Tool{Name:"show"},nil)
}
`,
		"services/second/internal/alpha/adapters/inbound/routes.go": `package inbound
import "github.com/modelcontextprotocol/go-sdk/mcp"
func Register(s *mcp.Server) { s.AddTool(&mcp.Tool{Name:"show"},nil) }`,
	})
	for _, file := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join("../../../runtimes/go", file))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, file), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("expected three duplicate registrations, got %v", got)
	}
	for i, want := range []string{"GRT301", "GRT302", "GRT303"} {
		d := got[i]
		if d.Rule != want || d.File != "internal/beta/adapters/inbound/routes.go" || d.Line != 8+i || !strings.Contains(d.Remediation, "internal/alpha/adapters/inbound/routes.go:") {
			t.Errorf("unexpected diagnostic %v", d)
		}
	}
	again, err := Scan(dir)
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatalf("unstable diagnostics %v / %v", again, err)
	}
}
