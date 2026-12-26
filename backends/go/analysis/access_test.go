package check

import (
	"go/ast"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/source"
)

func TestProtectedNativeMetadataMustContainResolvableComposedOperations(t *testing.T) {
	dir := fixture(t, map[string]string{
		"internal/shipping/adapters/inbound/registrations.go": `package inbound
import "github.com/danielgtaylor/huma/v2"
var configured = map[string]any{"groot.dev/operationId":"operation:shipping/preview"}
const quote = "operation:shipping/quote"
func Install(api huma.API) {
 huma.Register[struct{},struct{}](api,huma.Operation{Metadata:map[string]any{"groot.dev/operationId":"operation:shipping/preview"}},nil)
 huma.Register[struct{},struct{}](api,huma.Operation{Metadata:configured},nil)
 huma.Register[struct{},struct{}](api,huma.Operation{Metadata:map[string]any{"groot.dev/operationId":"operation:shipping/preview","groot.dev/uses":[]string{quote}}},nil)
}`,
	})
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join("../../../runtimes/go", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	packages, err := source.Load(dir, "./internal/shipping/adapters/inbound")
	if err != nil {
		t.Fatal(err)
	}
	p := packages[0]
	if err := source.Ready(p); err != nil {
		t.Fatal(err)
	}
	var issues []Diagnostic
	for node := range ast.Preorder(p.Syntax[0]) {
		if call, ok := node.(*ast.CallExpr); ok {
			required := []string{"operation:shipping/preview", "operation:shipping/quote"}
			if issue := checkRegistrationAccess(dir, p, call, required); issue != nil {
				issues = append(issues, *issue)
			}
		}
	}
	if len(issues) != 2 || issues[0].Rule != "GRT305" ||
		!strings.Contains(issues[0].Chain[1], "missing groot.dev/uses: operation:shipping/quote") ||
		!strings.Contains(issues[1].Chain[1], "cannot resolve the Metadata map") {
		t.Fatalf("unexpected protected operation diagnostics: %+v", issues)
	}
}
