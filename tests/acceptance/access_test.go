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
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// These are test-only identities. No test service listens outside loopback.
const exampleTypeScriptAccess = `import { Effect } from "effect"
import { Access } from "@groot/typescript-runtime"

export const policy: Access.Policy = {
  authenticate: credentials => {
    switch (credentials.bearer) {
      case "reader":
      case "editor":
      case "preview-only":
        return Effect.succeed({ subject: credentials.bearer, workspace: "verified" })
      case "outage":
        return Effect.fail(new Error("private-auth-diagnostic"))
      default:
        return Effect.fail(new Access.Unauthenticated())
    }
  },
  authorize: (principal, operation) => Effect.succeed(
    principal.workspace === "verified" && (principal.subject === "preview-only"
      ? operation === "operation:shipping/preview"
      : operation === "operation:shipping/quote" ||
        operation === "operation:shipping/compare" ||
        (operation === "operation:shipping/tax" || operation === "operation:shipping/preview") && principal.subject === "editor")
  )
}
`

const exampleGoAccess = `package bootstrap

import (
    "context"
    "errors"
    "github.com/techsavvyash/groot/runtimes/go/access"
)

var policy = access.Policy{
  Authenticate: func(ctx context.Context, credentials access.Credentials) (access.Principal, error) {
    switch credentials.Bearer {
      case "reader", "editor", "preview-only":
        return access.Principal{Subject: credentials.Bearer, Workspace: "verified"}, nil
      case "outage":
        return access.Principal{}, errors.New("private-auth-diagnostic")
      default:
        return access.Principal{}, access.ErrUnauthenticated
    }
  },
  Authorize: func(ctx context.Context, actor access.Principal, operation string) (bool, error) {
    if actor.Subject == "preview-only" {
      return operation == "operation:shipping/preview", nil
    }
    switch operation {
    case "operation:shipping/quote", "operation:shipping/compare":
      return actor.Workspace == "verified", nil
    case "operation:shipping/tax", "operation:shipping/preview":
      return actor.Subject == "editor", nil
    }
    return false, nil
  },
}
`

type policyClient struct{ token string }

func (c policyClient) RoundTrip(r *http.Request) (*http.Response, error) {
	copy := r.Clone(r.Context())
	if c.token != "" {
		copy.Header.Set("Authorization", "Bearer "+c.token)
	}
	copy.Header.Set("X-Groot-Workspace", "unverified")
	return http.DefaultTransport.RoundTrip(copy)
}

// Verify generated composition with real policy callbacks and the native
// MCP client. The composed tool must never call a forbidden dependency.
func TestGeneratedAccessPolicy(t *testing.T) {
	if os.Getenv("GROOT_ACCEPTANCE") != "1" {
		t.Skip("requires native services")
	}
	dir := t.TempDir()
	cli := filepath.Join(dir, "groot")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "./cmd/groot")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v %s", err, out)
	}
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GROOT_") && !strings.HasPrefix(entry, "GOWORK=") {
			env = append(env, entry)
		}
	}
	env = append(env, "GOWORK=off")
	for _, lang := range []string{"go", "typescript"} {
		t.Run(lang, func(t *testing.T) {
			work := t.TempDir()
			run := func(args ...string) []byte {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), cli, args...)
				cmd.Dir, cmd.Env = work, env
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("groot %v: %v %s", args, err, out)
				}
				return out
			}
			run("new", "shipping", "--lang", lang)
			work = filepath.Join(work, "shipping")
			run("generate", "service", "shipping/quote")
			run("generate", "service", "shipping/tax")
			run("generate", "http", "shipping/quote")
			run("generate", "mcp", "shipping/quote")
			run("generate", "port", "inbound", "shipping/preview", "--implementation", "Quote")
			run("generate", "http", "shipping/preview", "--uses", "Preview")
			run("generate", "mcp", "shipping/preview", "--uses", "Preview")
			run("generate", "http", "shipping/compare", "--uses", "Preview,Tax")
			run("generate", "mcp", "shipping/compare", "--uses", "Preview,Tax")
			run("generate", "error", "shipping/invalid-order", "--kind", "invalid")
			run("generate", "error", "shipping/stale-quote", "--kind", "precondition_failed", "--detail", "limit:integer")
			configureGeneratedFault(t, work, lang)
			bootstrap := filepath.Join(work, "internal", "bootstrap")
			extension, policy := ".go", exampleGoAccess
			find, replacement := "groot.Application{", "groot.Application{\n Access: &policy,"
			if lang == "typescript" {
				bootstrap = filepath.Join(work, "src", "bootstrap")
				extension, policy = ".ts", exampleTypeScriptAccess
				find, replacement = "Groot.application({", "Groot.application({ access: policy,"
			}
			file := filepath.Join(bootstrap, "application"+extension)
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(bootstrap, "policy"+extension), []byte(policy), 0644); err != nil {
				t.Fatal(err)
			}
			newSource := bytes.Replace(source, []byte(find), []byte(replacement), 1)
			if bytes.Equal(source, newSource) {
				t.Fatal("cannot locate public application declaration")
			}
			if lang == "typescript" {
				newSource = append([]byte("import { policy } from \"./policy.js\"\n"), newSource...)
			}
			if err = os.WriteFile(file, newSource, 0644); err != nil {
				t.Fatal(err)
			}
			run("wire")
			run("check")
			if lang == "go" {
				verifyGoAuthorizationMetadata(t, cli, work, env)
			}
			openapi := run("openapi")
			tools := run("mcp", "tools")
			verifyProtectedContracts(t, openapi, tools)
			run("build")
			app := filepath.Join(work, "dist", "app")
			binary := []string{filepath.Join(app, "service")}
			if lang == "typescript" {
				binary = []string{"node", "index.js"}
			}
			url := startProfile(t, app, binary, append(env, "GROOT_ENV=production"), func(log string) {
				if strings.Contains(log, "private-auth-diagnostic") {
					t.Fatal("policy error in logs")
				}
			})
			verifyPolicy(t, url)
		})
	}
}

func verifyGoAuthorizationMetadata(t *testing.T, cli, project string, env []string) {
	t.Helper()
	file := filepath.Join(project, "internal/shipping/adapters/inbound/httpapi/preview.go")
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.WriteFile(file, original, 0644); err != nil {
			t.Error(err)
		}
	}()
	required := `[]string{"operation:shipping/quote"}`
	if !bytes.Contains(original, []byte(required)) {
		t.Fatalf("alias registration does not require its underlying operation: %s", original)
	}
	for _, edit := range []struct{ before, after, detail string }{
		{required, `[]string{}`, "operation:shipping/quote"},
		{`Metadata: map[string]any{`, `Metadata: hideAccessMap(map[string]any{`, "cannot resolve the Metadata map"},
	} {
		source := bytes.Replace(original, []byte(edit.before), []byte(edit.after), 1)
		if strings.HasPrefix(edit.after, "Metadata") {
			source = bytes.Replace(source, []byte(required+"}}"), []byte(required+"})}"), 1)
			source = append(source, []byte("\nfunc hideAccessMap(metadata map[string]any) map[string]any { return metadata }\n")...)
		}
		if err := os.WriteFile(file, source, 0644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), cli, "check", "--json")
		cmd.Dir, cmd.Env = project, env
		output, err := cmd.Output()
		if err == nil || !bytes.Contains(output, []byte("GRT305")) || !bytes.Contains(output, []byte(edit.detail)) {
			t.Fatalf("protected metadata tampering was not diagnosed: %v: %s", err, output)
		}
	}
}

func configureGeneratedFault(t *testing.T, root, language string) {
	t.Helper()
	update := func(relative string, replacements ...string) {
		t.Helper()
		file := filepath.Join(root, filepath.FromSlash(relative))
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(replacements); i += 2 {
			old, next := []byte(replacements[i]), []byte(replacements[i+1])
			if !bytes.Contains(source, old) {
				t.Fatalf("generated fault insertion point missing in %s", relative)
			}
			source = bytes.Replace(source, old, next, 1)
		}
		if err := os.WriteFile(file, source, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if language == "typescript" {
		for _, transport := range []string{"http", "mcp"} {
			update("src/modules/shipping/adapters/inbound/"+transport+"/compare.ts",
				`import * as Effect`, `import { InvalidOrder } from "../../../errors/invalid-order.js"
import { StaleQuote } from "../../../errors/stale-quote.js"`+"\n"+`import * as Effect`,
				`declaredErrors: readonly string[] = []`, `declaredErrors: readonly string[] = ["shipping.invalid_order", "shipping.stale_quote"]`,
				`return Effect.gen`, `if (input.value === "stale") return Effect.fail(new Error("private fault detail", { cause: new StaleQuote({ details: { limit: 15 } }) }))
  if (input.value === "rejected") return Effect.fail(new Error("private fault detail", { cause: new InvalidOrder({}) }))`+"\n  "+`return Effect.gen`)
		}
		return
	}
	update("internal/shipping/adapters/inbound/httpapi/compare.go",
		`"context"`, `"context"`+"\n"+`"fmt"`+"\n"+`"github.com/techsavvyash/groot/runtimes/go/fault"
"github.com/techsavvyash/groot/runtimes/go/httpx"`,
		`Path: "/v1/shipping/compare",`, `Path: "/v1/shipping/compare", Errors: []int{400,412},`,
		`value1, err :=`, `if input.Body.Value == "stale" {
            failure := fault.WithDetails(inbound.ErrStaleQuote, map[string]any{"limit":15})
            return nil, httpx.Public(ctx, fmt.Errorf("private fault detail: %w", failure), inbound.ErrStaleQuote)
        }
        if input.Body.Value == "rejected" { return nil, httpx.Public(ctx, fmt.Errorf("private fault detail: %w", inbound.ErrInvalidOrder), inbound.ErrInvalidOrder) }`+"\n"+`value1, err :=`)
	update("internal/shipping/adapters/inbound/mcp/compare.go",
		`"context"`, `"context"`+"\n"+`"fmt"`+"\n"+`"github.com/techsavvyash/groot/runtimes/go/fault"
"github.com/techsavvyash/groot/runtimes/go/mcpx"`,
		`value1, err :=`, `if input.Value == "stale" {
            failure := fault.WithDetails(inbound.ErrStaleQuote, map[string]any{"limit":15})
            return mcpx.Public(ctx, fmt.Errorf("private fault detail: %w", failure), inbound.ErrStaleQuote), CompareOutput{}, nil
        }
        if input.Value == "rejected" { return mcpx.Public(ctx, fmt.Errorf("private fault detail: %w", inbound.ErrInvalidOrder), inbound.ErrInvalidOrder), CompareOutput{}, nil }`+"\n"+`value1, err :=`)
}

func verifyProtectedContracts(t *testing.T, openapi, tools []byte) {
	t.Helper()
	var doc struct {
		Components struct {
			SecuritySchemes map[string]struct{ Type, Scheme string }
		}
		Security []map[string][]string
		Paths    map[string]map[string]struct{ Responses map[string]json.RawMessage }
		Access   map[string]string `json:"x-groot-access"`
	}
	if err := json.Unmarshal(openapi, &doc); err != nil {
		t.Fatal(err)
	}
	bearer := doc.Components.SecuritySchemes["GrootBearer"]
	if bearer.Type != "http" || bearer.Scheme != "bearer" || len(doc.Security) != 1 ||
		doc.Security[0]["GrootBearer"] == nil || doc.Access["authorization"] != "operation" {
		t.Fatalf("missing bearer policy contract: %s", openapi)
	}
	responses := doc.Paths["/v1/shipping/quote"]["post"].Responses
	for _, status := range []string{"401", "403", "503"} {
		if len(responses[status]) == 0 {
			t.Fatalf("missing access response %s", status)
		}
	}
	if !bytes.Contains(openapi, []byte("shipping.invalid_order")) || !bytes.Contains(tools, []byte("shipping.invalid_order")) {
		t.Fatal("generated native contracts omitted the declared failure")
	}

	declared := doc.Paths["/v1/shipping/compare"]["post"].Responses["412"]
	for _, contract := range [][]byte{declared, tools} {
		if !bytes.Contains(contract, []byte("shipping.stale_quote")) ||
			!bytes.Contains(contract, []byte(`"limit"`)) || !bytes.Contains(contract, []byte(`"integer"`)) {
			t.Fatalf("missing generated failure or detail schema: %s", contract)
		}
	}

	var discovery mcp.ListToolsResult
	if err := json.Unmarshal(tools, &discovery); err != nil {
		t.Fatal(err)
	}
	if len(discovery.Tools) != 3 {
		t.Fatalf("static discovery has wrong surface: %s", tools)
	}
	for _, tool := range discovery.Tools {
		assertAccessTool(t, tool)
	}
	for _, doc := range [][]byte{openapi, tools} {
		if bytes.Contains(doc, []byte("private-auth-diagnostic")) || bytes.Contains(doc, []byte("unverified")) {
			t.Fatal("public contract exposed private policy details")
		}
	}
}

func assertAccessTool(t *testing.T, tool *mcp.Tool) {
	t.Helper()
	marker, ok := tool.Meta["groot.dev/access"].(map[string]any)
	if !ok || marker["scheme"] != "bearer" || marker["authorization"] != "operation" || marker["discovery"] != "authorized" {
		t.Fatalf("tool %s omitted protected discovery metadata: %+v", tool.Name, tool.Meta)
	}
}

func verifyPolicy(t *testing.T, url string) {
	t.Helper()
	for _, sample := range []struct {
		token, path string
		status      int
	}{
		{"", "/healthz", 200}, {"", "/readyz", 200}, {"", "/v1/shipping/quote", 401},
		{"outage", "/v1/shipping/quote", 503}, {"reader", "/v1/shipping/quote", 200},
		{"reader", "/v1/shipping/preview", 403}, {"preview-only", "/v1/shipping/preview", 403},
		{"editor", "/v1/shipping/preview", 200},
		{"reader", "/v1/shipping/compare", 403}, {"editor", "/v1/shipping/compare", 200},
		{"editor", "/openapi.json", 404}, {"editor", "/docs", 404},
	} {
		client := &http.Client{Transport: policyClient{sample.token}, Timeout: 4 * time.Second}
		method := "GET"
		if strings.HasPrefix(sample.path, "/v1/") {
			method = "POST"
		}
		req, err := http.NewRequestWithContext(t.Context(), method, url+sample.path, strings.NewReader(`{"value":"parcel"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		if err != nil || bytes.Contains(body, []byte("private-auth-diagnostic")) || response.StatusCode != sample.status {
			t.Fatalf("HTTP %s as %q expected %d got %d, read error %v", sample.path, sample.token, sample.status, response.StatusCode, err)
		}
	}
	client := &http.Client{Transport: policyClient{"editor"}, Timeout: 4 * time.Second}
	for _, sample := range []struct {
		input, code string
		status      int
	}{
		{"rejected", "shipping.invalid_order", http.StatusBadRequest},
		{"stale", "shipping.stale_quote", http.StatusPreconditionFailed},
	} {
		request, err := http.NewRequestWithContext(t.Context(), "POST", url+"/v1/shipping/compare", strings.NewReader(`{"value":"`+sample.input+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		var failure struct {
			Code, Message string
			Details       map[string]int
		}
		if err != nil || response.StatusCode != sample.status || json.Unmarshal(body, &failure) != nil ||
			failure.Code != sample.code || bytes.Contains(body, []byte("private fault detail")) {
			t.Fatalf("unsafe or missing HTTP failure: %d %s %v", response.StatusCode, body, err)
		}
		if sample.input == "stale" && (failure.Message != "Stale quote" || len(failure.Details) != 1 || failure.Details["limit"] != 15) {
			t.Fatalf("wrong generated message or details: %s", body)
		}
		if sample.input == "rejected" && failure.Details != nil {
			t.Fatalf("unexpected details on a plain failure: %s", body)
		}
	}

	for _, token := range []string{"reader", "editor", "preview-only"} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		sdk := mcp.NewClient(&mcp.Implementation{Name: "access-check", Version: "1"}, nil)
		session, err := sdk.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url + "/mcp", HTTPClient: &http.Client{Transport: policyClient{token}}}, nil)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		list, err := session.ListTools(ctx, nil)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, tool := range list.Tools {
			assertAccessTool(t, tool)
			names[tool.Name] = true
		}
		full := token == "editor"
		if names["shipping_quote"] != (token != "preview-only") || names["shipping_preview"] != full ||
			names["shipping_compare"] != full || names["shipping_tax"] {
			cancel()
			t.Fatalf("unexpected tools for %q: %v", token, names)
		}
		for _, tool := range []string{"shipping_quote", "shipping_compare", "shipping_preview"} {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]string{"value": "parcel"}})
			deny := token == "preview-only" || tool != "shipping_quote" && !full
			if err != nil || result.IsError != deny {
				cancel()
				t.Fatalf("unexpected call result for %q using %s: %v", token, tool, err)
			}
		}
		if full {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "shipping_compare", Arguments: map[string]string{"value": "rejected"}})
			if err != nil || !result.IsError {
				t.Fatalf("expected declared tool rejection: %v %v", result, err)
			}
			payload, _ := json.Marshal(result)
			if !bytes.Contains(payload, []byte("shipping.invalid_order")) || bytes.Contains(payload, []byte("private fault detail")) {
				t.Fatalf("unsafe or missing MCP fault: %s", payload)
			}
			stale, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "shipping_compare", Arguments: map[string]string{"value": "stale"}})
			if err != nil || !stale.IsError || stale.Meta["groot.dev/code"] != "shipping.stale_quote" {
				t.Fatalf("missing typed MCP rejection: %v %v", stale, err)
			}
			details, err := json.Marshal(stale.Meta["groot.dev/details"])
			payload, _ = json.Marshal(stale)
			if err != nil || string(details) != `{"limit":15}` || bytes.Contains(payload, []byte("private fault detail")) {
				t.Fatalf("unsafe or missing typed MCP failure: %s", payload)
			}
		}
		_ = session.Close()
		cancel()
	}
}
