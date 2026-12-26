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
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// One public operation may expose two different wire contracts. Drive each
// through a real generated application, with clients reading its public schema.
func TestTypedNativeContracts(t *testing.T) {
	if os.Getenv("GROOT_ACCEPTANCE") != "1" {
		t.Skip("set GROOT_ACCEPTANCE=1 to run generated services")
	}
	cli := filepath.Join(t.TempDir(), "groot")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "./cmd/groot")
	build.Dir = "../.."
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, data)
	}
	env := []string{"GOWORK=off"}
	for _, pair := range os.Environ() {
		if !strings.HasPrefix(pair, "GROOT_") && !strings.HasPrefix(pair, "GOWORK=") {
			env = append(env, pair)
		}
	}
	for _, lang := range []string{"go", "typescript"} {
		t.Run(lang, func(t *testing.T) {
			project := t.TempDir()
			run := func(args ...string) []byte {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), cli, args...)
				cmd.Env, cmd.Dir = env, project
				var logs bytes.Buffer
				cmd.Stderr = &logs
				data, err := cmd.Output()
				if err != nil {
					t.Fatalf("groot %v: %s %s (%v)", args, logs.Bytes(), data, err)
				}
				return data
			}
			run("new", "shipping", "--lang", lang)
			project = filepath.Join(project, "shipping")
			run("generate", "service", "shipping/quote")
			for _, transport := range []string{"http", "mcp"} {
				run("generate", transport, "shipping/estimate", "--uses", "Quote")
			}
			binary := []string{filepath.Join(project, "service")}
			src, ext := "internal/shipping/adapters/inbound", ".go"
			if lang == "typescript" {
				src, ext = "src/modules/shipping/adapters/inbound", ".ts"
				binary = []string{"node", "dist/index.js"}
			}
			for _, transport := range []string{"http", "mcp"} {
				fixture, err := os.ReadFile(filepath.Join("testdata", "typed", transport+ext))
				if err != nil {
					t.Fatal(err)
				}
				folder := transport
				if folder == "http" && lang == "go" {
					folder = "httpapi"
				}
				target := filepath.Join(project, src, folder, "estimate"+ext)
				if _, err := os.Stat(target); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, fixture, 0644); err != nil {
					t.Fatal(err)
				}
			}
			run("wire")
			run("check")
			model := run("inspect", "--full", "--json")
			openapi, listing := run("openapi", "--json"), run("mcp", "tools", "--json")
			run("contracts", "export")
			run("build")
			root := startProfile(t, project, binary, env)
			t.Run("HTTP and MCP", func(t *testing.T) { checkTypedHost(t, root, openapi, listing) })
			t.Run("wire facts", func(t *testing.T) { checkTypedFacts(t, model) })
		})
	}
}

func checkTypedHost(t *testing.T, root string, schema, listing []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	decode := func(data []byte) map[string]any {
		t.Helper()
		var document map[string]any
		if err := json.Unmarshal(data, &document); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		return document
	}
	request := func(method, path, payload string, ok bool) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, root+path, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		content, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
		if err != nil || ok && response.StatusCode != 200 || !ok && (response.StatusCode < 400 || response.StatusCode >= 500) {
			t.Fatalf("%s status=%s content=%s (%v)", path, response.Status, content, err)
		}
		return content
	}
	if !reflect.DeepEqual(decode(schema), decode(request("GET", "/openapi.json", "", true))) {
		t.Error("offline OpenAPI differs from live OpenAPI")
	}
	for _, word := range []string{`"/v2/rates"`, `"items"`, `"note"`, `"minLength"`, `"remote"`, `"receipt"`} {
		if !bytes.Contains(schema, []byte(word)) {
			t.Errorf("missing %s in OpenAPI", word)
		}
	}
	for _, body := range []string{`{"items":[{"sku":"box","zone":"city"}],"note":null}`, `{"items":[{"sku":"box","zone":"remote"}]}`} {
		output := decode(request("POST", "/v2/rates", body, true))
		if !reflect.DeepEqual(output["receipt"], map[string]any{"sku": "box", "count": float64(1)}) {
			t.Fatalf("wrong receipt %v", output)
		}
	}
	for _, body := range []string{`{"items":[{"sku":"a","zone":"city"}]}`, `{"items":[{"sku":"box","zone":"other"}]}`, `{"parcel":"box"}`} {
		request("POST", "/v2/rates", body, false)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "typed", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: root + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "calculate_rate" {
		t.Fatalf("tool discovery: %+v %v", tools, err)
	}
	live, err := json.Marshal(tools)
	if err != nil || !reflect.DeepEqual(decode(live)["tools"], decode(listing)["tools"]) {
		t.Errorf("tool schema drift\nexport %s\nlive %s", listing, live)
	}
	response, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "calculate_rate", Arguments: map[string]string{"parcel": "box"}})
	if err != nil || response.IsError {
		t.Fatalf("valid tool call failed: %v", err)
	}
	data, err := json.Marshal(response.StructuredContent)
	if err != nil || decode(data)["label"] != "box" {
		t.Fatalf("tool output %s %v", data, err)
	}
	invalid, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "calculate_rate", Arguments: map[string]int{"parcel": 3}})
	if err == nil && !invalid.IsError {
		t.Fatal("tool accepted invalid types")
	}
}

func checkTypedFacts(t *testing.T, data []byte) {
	type endpoint struct {
		ID, OperationID, InputTypeID, OutputTypeID string
		Path, Name                                 struct{ Value string }
	}
	type field struct {
		Name, TypeID       string
		Optional, Nullable bool
		Constraints        map[string]float64
	}
	type shape struct {
		ID, Kind, BaseTypeID, ElementTypeID string
		Fields                              []field
		Values                              []string
		Constraints                         map[string]float64
	}
	var doc struct {
		Routes, Tools []endpoint
		Types         []shape
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Routes) != 1 || len(doc.Tools) != 1 {
		t.Fatalf("routes=%v tools=%v", doc.Routes, doc.Tools)
	}
	route, tool := doc.Routes[0], doc.Tools[0]
	if route.OperationID != "operation:shipping/estimate" || tool.OperationID != route.OperationID || route.Path.Value != "/v2/rates" || tool.Name.Value != "calculate_rate" {
		t.Errorf("identity or metadata drift: %+v %+v", route, tool)
	}
	types := map[string]shape{}
	for _, entry := range doc.Types {
		types[entry.ID] = entry
	}
	resolve := func(id string) shape {
		t.Helper()
		for hops := 0; hops <= len(types); hops++ {
			item, ok := types[id]
			if !ok {
				t.Fatalf("unknown type %q", id)
			}
			if item.Kind != "reference" && item.Kind != "alias" {
				return item
			}
			id = item.BaseTypeID
		}
		t.Fatalf("cyclic alias %q", id)
		return shape{}
	}
	need := func(id, name string) field {
		t.Helper()
		parent := resolve(id)
		for _, f := range parent.Fields {
			if f.Name == name {
				return f
			}
		}
		t.Fatalf("missing %q in %+v", name, parent)
		return field{}
	}
	note := need(route.InputTypeID, "note")
	if !note.Optional || !note.Nullable {
		t.Errorf("optional nullable field: %+v", note)
	}
	lines := resolve(need(route.InputTypeID, "items").TypeID)
	if lines.Kind != "list" {
		t.Fatalf("nested array not represented %+v", lines)
	}
	sku := need(lines.ElementTypeID, "sku")
	if sku.Constraints["minLength"] != 3 && resolve(sku.TypeID).Constraints["minLength"] != 3 {
		t.Errorf("SKU minimum length not represented: %+v", sku)
	}
	zone := resolve(need(lines.ElementTypeID, "zone").TypeID)
	if zone.Kind != "enum" || strings.Join(zone.Values, ",") != "city,remote" {
		t.Errorf("zone enum not represented: %+v", zone)
	}
	need(need(route.OutputTypeID, "receipt").TypeID, "count")
	need(tool.InputTypeID, "parcel")
	need(tool.OutputTypeID, "label")
}
