//go:build unix

package acceptance_test

import (
	"bytes"
	"context"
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
        return Effect.succeed({ subject: credentials.bearer, workspace: "verified" })
      case "outage":
        return Effect.fail(new Error("private-auth-diagnostic"))
      default:
        return Effect.fail(new Access.Unauthenticated())
    }
  },
  authorize: (principal, operation) => Effect.succeed(
    principal.workspace === "verified" && (
      operation === "operation:shipping/quote" ||
      operation === "operation:shipping/compare" ||
      operation === "operation:shipping/tax" && principal.subject === "editor"
    )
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
      case "reader", "editor":
        return access.Principal{Subject: credentials.Bearer, Workspace: "verified"}, nil
      case "outage":
        return access.Principal{}, errors.New("private-auth-diagnostic")
      default:
        return access.Principal{}, access.ErrUnauthenticated
    }
  },
  Authorize: func(ctx context.Context, actor access.Principal, operation string) (bool, error) {
    switch operation {
    case "operation:shipping/quote", "operation:shipping/compare":
      return actor.Workspace == "verified", nil
    case "operation:shipping/tax":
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
			run("generate", "http", "shipping/compare", "--uses", "Quote,Tax")
			run("generate", "mcp", "shipping/compare", "--uses", "Quote,Tax")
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

func verifyPolicy(t *testing.T, url string) {
	t.Helper()
	for _, sample := range []struct {
		token, path string
		status      int
	}{
		{"", "/healthz", 200}, {"", "/readyz", 200}, {"", "/v1/shipping/quote", 401},
		{"outage", "/v1/shipping/quote", 503}, {"reader", "/v1/shipping/quote", 200},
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
	for _, token := range []string{"reader", "editor"} {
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
			names[tool.Name] = true
		}
		full := token == "editor"
		if !names["shipping_quote"] || names["shipping_compare"] != full || names["shipping_tax"] {
			cancel()
			t.Fatalf("unexpected tools for %q: %v", token, names)
		}
		for _, tool := range []string{"shipping_quote", "shipping_compare"} {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]string{"value": "parcel"}})
			deny := tool == "shipping_compare" && !full
			if err != nil || result.IsError != deny {
				cancel()
				t.Fatalf("unexpected call result for %q using %s: %v", token, tool, err)
			}
		}
		_ = session.Close()
		cancel()
	}
}
