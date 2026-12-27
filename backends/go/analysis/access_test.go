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
type named string
const customID named = "operation:shipping/preview"
const customQuote named = "operation:shipping/quote"
func Install(api huma.API) {
 huma.Register[struct{},struct{}](api,huma.Operation{Metadata:map[string]any{"groot.dev/operationId":"operation:shipping/preview"}},nil)
 huma.Register[struct{},struct{}](api,huma.Operation{Metadata:configured},nil)
 huma.Register[struct{},struct{}](api,huma.Operation{Metadata:map[string]any{"groot.dev/operationId":"operation:shipping/preview","groot.dev/uses":&[]string{quote}}},nil)
 huma.Register[struct{},struct{}](api,huma.Operation{Metadata:map[string]any{"groot.dev/operationId":customID,"groot.dev/uses":[]string{quote}}},nil)
 huma.Register[struct{},struct{}](api,huma.Operation{Metadata:map[string]any{"groot.dev/operationId":"operation:shipping/preview","groot.dev/uses":[]any{customQuote}}},nil)
 huma.Register[struct{},struct{}](api,huma.Operation{Metadata:map[string]any{"groot.dev/operationId":"operation:shipping/preview","groot.dev/uses":[]string{quote}}},nil)
}
func InstallWithoutInputs(api huma.API) {
 huma.Register[struct{},struct{}](api,huma.Operation{OperationID:"native-fallback"},nil)
 huma.Get[struct{},struct{}](api,"/native-fallback",nil)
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
	for _, declaration := range p.Syntax[0].Decls {
		fn, ok := declaration.(*ast.FuncDecl)
		if !ok {
			continue
		}
		var required []string
		if fn.Name.Name == "Install" {
			required = []string{"operation:shipping/preview", "operation:shipping/quote"}
		}
		for node := range ast.Preorder(fn) {
			if call, ok := node.(*ast.CallExpr); ok {
				if issue := checkRegistrationAccess(dir, p, call, required); issue != nil {
					issues = append(issues, *issue)
				}
			}
		}
	}
	if len(issues) != 7 || issues[0].Rule != "GRT305" ||
		!strings.Contains(issues[0].Chain[1], "missing groot.dev/uses: operation:shipping/quote") ||
		!strings.Contains(issues[1].Chain[1], "cannot resolve the Metadata map") ||
		!strings.Contains(issues[2].Chain[1], "cannot resolve groot.dev/uses as an inline string list") ||
		!strings.Contains(issues[3].Chain[1], "cannot resolve groot.dev/operationId") ||
		!strings.Contains(issues[4].Chain[1], "cannot resolve a canonical operation in groot.dev/uses") ||
		!strings.Contains(issues[5].Chain[1], "missing groot.dev/operationId") ||
		!strings.Contains(issues[6].Chain[1], "cannot resolve the protected registration descriptor") {
		t.Fatalf("unexpected protected operation diagnostics: %+v", issues)
	}
}
