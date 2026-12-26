//go:build unix

package acceptance_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Keep a real user workflow here. Neither the exported discovery documents nor
// the running hosts are mocks. A service alone must never make a method public.
func TestExportedContracts(t *testing.T) {
	if os.Getenv("GROOT_ACCEPTANCE") != "1" {
		t.Skip("set GROOT_ACCEPTANCE=1 to create and exercise native projects")
	}
	cli := filepath.Join(t.TempDir(), "groot")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "./cmd/groot")
	build.Dir = "../.."
	if result, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %s %v", result, err)
	}
	env := []string{"GOWORK=off"}
	for _, pair := range os.Environ() {
		if !strings.HasPrefix(pair, "GROOT_") && !strings.HasPrefix(pair, "GOWORK=") {
			env = append(env, pair)
		}
	}
	for _, lang := range []string{"go", "typescript"} {
		t.Run(lang, func(t *testing.T) {
			project := filepath.Join(t.TempDir(), "user projects")
			if err := os.Mkdir(project, 0755); err != nil {
				t.Fatal(err)
			}
			invoke := func(fail bool, args ...string) []byte {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), cli, args...)
				cmd.Dir, cmd.Env = project, env
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				if err := cmd.Run(); fail != (err != nil) {
					t.Fatalf("groot %v: %v\n%s\n%s", args, err, stdout.Bytes(), stderr.Bytes())
				}
				return stdout.Bytes()
			}
			run := func(args ...string) []byte { t.Helper(); return invoke(false, args...) }
			run("new", "shipping", "--lang", lang)
			project = filepath.Join(project, "shipping")
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(project, path))
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			write := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(project, path), data, 0644); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"quote", "estimate", "private"} {
				run("generate", "service", "shipping/"+name)
			}
			estimate, private := "internal/shipping/app/estimate.go", "internal/shipping/app/private.go"
			if lang == "typescript" {
				estimate, private = "src/modules/shipping/app/estimate.ts", "src/modules/shipping/app/private.ts"
			}
			untouched := map[string][]byte{
				estimate:    read(estimate),
				private:     read(private),
				"README.md": []byte("Handwritten walkthrough notes.\n"),
			}
			write("README.md", untouched["README.md"])
			run("generate", "http", "shipping/quote")
			run("generate", "mcp", "shipping/compare", "--uses", "Quote,Estimate", "--controller", "Estimates")
			file, find, replacement := "internal/shipping/app/quote.go", "return value, ctx.Err()", `if value == "parcel" {
					return "rated-" + value, ctx.Err()
				}
				return value, ctx.Err()`
			if lang == "typescript" {
				file, find, replacement = "src/modules/shipping/app/quote.ts", "Effect.succeed(value)", `Effect.succeed(value === "parcel" ? "rated-" + value : value)`
			}
			before := read(file)
			if bytes.Count(before, []byte(find)) != 1 {
				t.Fatalf("starter business rule changed in %s", file)
			}
			edited := bytes.Replace(before, []byte(find), []byte(replacement), 1)
			write(file, edited)
			run("wire")
			stable := contractSourceSnapshot(t, project)
			invoke(true, "generate", "service", "shipping/quote")
			run("wire")
			if actual := contractSourceSnapshot(t, project); !reflect.DeepEqual(stable, actual) {
				t.Fatal("repeat generation or wiring changed source files")
			}
			if lang == "typescript" {
				lock := read("package-lock.json")
				runContractNative(t, project, env, "npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund")
				if !bytes.Equal(lock, read("package-lock.json")) {
					t.Fatal("npm ci changed the dependency lock")
				}
				runContractNative(t, project, env, "npm", "test")
			} else {
				lock := read("go.sum")
				runContractNative(t, project, env, "go", "mod", "download")
				runContractNative(t, project, env, "go", "mod", "verify")
				runContractNative(t, project, env, "go", "test", "-mod=readonly", "./...")
				if !bytes.Equal(lock, read("go.sum")) {
					t.Fatal("native dependency verification changed go.sum")
				}
			}
			openapi, tools := run("openapi", "--json"), run("mcp", "tools", "--json")
			if !bytes.Equal(tools, run("tools", "--json")) {
				t.Fatal("tool listing changed")
			}
			for _, args := range [][]string{{"routes", "--json"}, {"routes", "--env", "test", "--json"}} {
				routes := run(args...)
				if !bytes.Contains(routes, []byte("/v1/shipping/quote")) || bytes.Contains(routes, []byte("private")) {
					t.Fatalf("routes: %s", routes)
				}
			}
			// Missing contracts are allowed in a new project only until the
			// developer asks for a check or elects to track the export.
			invoke(true, "contracts", "check")
			run("contracts", "export", "--json")
			run("contracts", "check")
			for _, key := range []string{"openapi", "mcp"} {
				name := "api/" + key + ".json"
				data := read(name)
				write(name, append(data, ' '))
				invoke(true, "contracts", "check")
				report := invoke(true, "check", "--json")
				if !bytes.Contains(report, []byte("GRT401")) || !bytes.Equal(read(name), append(data, ' ')) {
					t.Fatalf("missing drift gate or unexpected rewrite: %s", report)
				}
				run("contracts", "export")
				if !bytes.Equal(data, read(name)) {
					t.Fatalf("unstable export of %s", name)
				}
			}
			run("check")
			run("build")
			for key, expected := range map[string][]byte{"openapi": openapi, "mcp": tools} {
				for _, dir := range []string{"api/", "dist/contracts/"} {
					path := dir + key + ".json"
					if !bytes.Equal(read(path), expected) {
						t.Fatalf("stale %s", path)
					}
				}
			}
			if !bytes.Equal(edited, read(file)) {
				t.Fatal("contract generation altered business logic")
			}
			for path, expected := range untouched {
				if !bytes.Equal(expected, read(path)) {
					t.Fatalf("unrelated file changed: %s", path)
				}
			}
			base := runContractArtifact(t, project, lang, read("dist/groot/manifest.json"), env)
			checkBusinessAPI(t, base, openapi, tools)
		})
	}
}

func contractSourceSnapshot(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	files := map[string][32]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case "node_modules", "dist", ".git":
				return filepath.SkipDir
			}
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[path] = sha256.Sum256(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func runContractNative(t *testing.T, dir string, env []string, program string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), program, args...)
	cmd.Dir, cmd.Env = dir, env
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", program, args, err, output)
	}
}

func runContractArtifact(t *testing.T, project, language string, manifest []byte, env []string) string {
	t.Helper()
	var report struct {
		Entrypoint string `json:"entrypoint"`
	}
	if err := json.Unmarshal(manifest, &report); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join("dist", "app")
	entry, err := filepath.Rel(bundle, filepath.FromSlash(report.Entrypoint))
	if err != nil || !filepath.IsLocal(entry) || entry == "." {
		t.Fatalf("invalid delivery entrypoint %q", report.Entrypoint)
	}
	detached := filepath.Join(filepath.Dir(project), "detached delivery")
	if err := os.CopyFS(detached, os.DirFS(filepath.Join(project, bundle))); err != nil {
		t.Fatal(err)
	}
	binary := []string{filepath.Join(detached, entry)}
	if language == "typescript" {
		node, err := exec.LookPath("node")
		if err != nil {
			t.Fatal(err)
		}
		node, err = filepath.Abs(node)
		if err != nil {
			t.Fatal(err)
		}
		binary = append([]string{node}, binary...)
	}
	emptyPath := filepath.Join(filepath.Dir(project), "empty executable path")
	if err := os.Mkdir(emptyPath, 0755); err != nil {
		t.Fatal(err)
	}
	runtimeEnv := []string{"PATH=" + emptyPath}
	for _, variable := range env {
		if !strings.HasPrefix(variable, "PATH=") {
			runtimeEnv = append(runtimeEnv, variable)
		}
	}
	return startProfile(t, detached, binary, runtimeEnv)
}

func checkBusinessAPI(t *testing.T, base string, openapi, tools []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		payload, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s: %s error=%v", method, path, resp.Status, err)
		}
		return payload
	}
	decode := func(raw []byte) map[string]any {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("invalid contract JSON: %v", err)
		}
		return doc
	}
	live := request("GET", "/openapi.json", "", 200)
	doc := decode(openapi)
	if !reflect.DeepEqual(doc, decode(live)) {
		t.Fatalf("OpenAPI drift\nexport %s\nlive %s", openapi, live)
	}
	paths, ok := doc["paths"].(map[string]any)
	const quote = "/v1/shipping/quote"
	if !ok || len(paths) != 1 || paths[quote] == nil {
		t.Fatal("unexpected private, management or missing HTTP endpoint")
	}
	request("POST", "/v1/shipping/private", `{"value":"parcel"}`, 404)
	output := request("POST", quote, `{"value":"parcel"}`, 200)
	if decode(output)["result"] != "rated-parcel" {
		t.Fatalf("HTTP bypassed service: %s", output)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "groot-contracts", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	listing, err := session.ListTools(ctx, nil)
	if err != nil || len(listing.Tools) != 1 || listing.Tools[0].Name != "shipping_compare" {
		t.Fatalf("unexpected MCP discovery: %v", err)
	}
	liveTools, err := json.Marshal(listing)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decode(tools)["tools"], decode(liveTools)["tools"]) {
		t.Fatalf("MCP discovery drift\nexport %s\nlive %s", tools, liveTools)
	}
	response, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "shipping_compare", Arguments: map[string]string{"value": "parcel"}})
	if err != nil || response.IsError {
		t.Fatalf("MCP invocation failed: %v", err)
	}
	body, err := json.Marshal(response.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var comparison struct {
		Results []string `json:"results"`
	}
	if err := json.Unmarshal(body, &comparison); err != nil || !reflect.DeepEqual(comparison.Results, []string{"rated-parcel", "parcel"}) {
		t.Fatalf("MCP bypassed Quote or Estimate: %s (%v)", body, err)
	}
}
