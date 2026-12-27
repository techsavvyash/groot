package model_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/backends/go/model"
	"github.com/techsavvyash/groot/internal/fullmodel"
)

func TestInspectTypedGoApplication(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	application := t.TempDir()
	t.Setenv("GOWORK", "off")
	write := func(path, data string) {
		t.Helper()
		path = filepath.Join(application, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	const groot = "github.com/techsavvyash/groot/runtimes/go"
	write("go.mod", fmt.Sprintf("module example.org/shop\n\ngo 1.25.0\n\nrequire %s v0.0.0\n\nreplace %s => %q\n", groot, groot, filepath.Join(root, "runtimes/go")))
	write("groot.yaml", "version: 1\nname: shop\nlanguage: go\ntransports: {http: {enabled: true}, mcp: {enabled: false}}\n")
	const payments = "example.org/shop/internal/payments/"
	write("internal/payments/ports/inbound/charge.go", `package inbound
import "context"
type Charge interface { Execute(context.Context,int64)(int64,error) }
`)
	write("internal/payments/ports/outbound/journal.go", `package outbound
type Journal interface { Record(int64) }
type ReadJournal interface { Count() int64 }
`)
	write("internal/payments/config.go", `package payments
import c "`+groot+`/config"
var Choice=c.Provider[any]("storage.provider",c.Values("memory","postgres"),c.Default("memory"))
var Prefix=c.String("route_prefix",c.Default("/v1"))
var Password=c.Secret("dsn",c.RequiredWhen(Choice,"postgres"))
var Config=c.Group("payments", Choice, Prefix,Password)
`)
	write("internal/payments/module.go", `package payments
import (
 "context"
 groot "`+groot+`"
 "`+payments+`ports/inbound"
 "`+payments+`ports/outbound"
)
var Module=groot.Module{Name:"payments",Exports:[]groot.PortRef{groot.Port[inbound.Charge]()},
 Services:groot.Services(groot.Provide(NewCharger).As(groot.Port[inbound.Charge]())),
 Families:[]groot.ProviderFamily{groot.Family("journal").As(groot.Port[outbound.Journal](),groot.Port[outbound.ReadJournal]()).Providers(
 groot.Provide(NewMemory).Named("memory"),groot.Provide(NewPostgres).Named("postgres"),
 ).Select(Choice)},
}
type Charger struct{ journal outbound.Journal }
func NewCharger(journal outbound.Journal)*Charger{ panic("do not construct during analysis") }
func (*Charger)Execute(_ context.Context,n int64)(int64,error){return n,nil}
type Memory struct{}
func NewMemory()*Memory{panic("do not construct during analysis")}
func (*Memory) Record(int64){}
func (*Memory) Count()int64{return 1}
type Postgres struct{}
func NewPostgres()(*Postgres,func(),error){panic("do not construct during analysis")}
func (*Postgres)Record(int64){}
func (*Postgres)Count()int64{return 2}
func init(){panic("do not run package initializers")}
`)
	write("internal/payments/adapters/inbound/httpapi/charge.go", `package httpapi
import (
 "context"
 "net/http"
 "github.com/danielgtaylor/huma/v2"
 root "example.org/shop/internal/payments"
 "`+payments+`ports/inbound"
 "`+groot+`/config"
)
type Envelope[T any] struct{Items []T `+"`json:\"items\"`"+`}
type LineItem struct{Amount string `+"`json:\"amount\" enum:\"city,remote\"`"+`; Maybe string `+"`json:\"maybe\" nullable:\"true\"`"+`; Never *string `+"`json:\"never\" nullable:\"false\"`"+`}
type ChargeInput struct{Body Envelope[LineItem]; RequestID string `+"`header:\"X-Request-ID\"`"+`}
type ChargeOutput struct{Body struct{Amount int64 `+"`json:\"amount\"`"+`}}
func RegisterCharge(api huma.API, charge inbound.Charge, settings config.Snapshot){
 huma.Register(api,huma.Operation{OperationID:"submit_payment",Method:http.MethodPost,Path:root.Prefix.Get(settings)+"/payments",Metadata:map[string]any{"groot.dev/operationId":"operation:payments/charge"}},
 func(ctx context.Context,in *ChargeInput)(*ChargeOutput,error){
  _,err:=charge.Execute(ctx,0)
  return nil,err
 })
}
`)
	write("internal/payments/adapters/inbound/mcp/charge.go", `package tools
import (
 "context"
 "github.com/modelcontextprotocol/go-sdk/mcp"
 "`+payments+`ports/inbound"
)
type Request struct{ Amount int64 `+"`json:\"amount\"`"+` }
type Response struct{ Result []int64 `+"`json:\"result\"`"+` }
func RegisterCharge(server *mcp.Server,charge inbound.Charge){
 c:=controller{charge:charge}
 c.register(server)
}
type controller struct{ charge inbound.Charge }
func (c *controller) register(server *mcp.Server) {
 mcp.AddTool(server,&mcp.Tool{
  Name:"charge_account",Meta:mcp.Meta{"groot.dev/operationId":"operation:payments/charge"},
  OutputSchema:map[string]any{"type":"object","additionalProperties":false,"required":[]string{"result"},
   "properties":map[string]any{"result":map[string]any{"type":"array","minItems":1,"maxItems":3,"items":map[string]any{"type":"integer"}}}},
 },c.execute)
}
func (c *controller) execute(ctx context.Context,_ *mcp.CallToolRequest,value Request)(*mcp.CallToolResult, Response,error){
 result,err:=c.charge.Execute(ctx,value.Amount)
 return nil,Response{[]int64{result}},err
}
`)
	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = application
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, output)
	}
	native, err := model.Inspect(application)
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"events", "links", "storage", "telemetry", "workflows"} {
		if _, present := native[section]; present {
			t.Fatalf("native model fabricated an empty declaration-only section %s", section)
		}
	}
	definitions, err := declarations.ReadConfig(application)
	if err != nil {
		t.Fatal(err)
	}
	document, err := fullmodel.Build(application, "shop", "go", native, definitions)
	if err != nil {
		t.Fatal(err)
	}
	if incomplete := fmt.Sprint(document["incomplete"]); !strings.Contains(incomplete, "workflows") {
		t.Fatalf("portable model lost the missing native workflow evidence: %s", incomplete)
	}
	find := func(section, id string) map[string]any {
		t.Helper()
		for _, value := range document[section].([]any) {
			item := value.(map[string]any)
			if item["id"] == id {
				return item
			}
		}
		t.Fatalf("%s is missing %s", section, id)
		return nil
	}
	route := find("routes", "route:payments/charge")
	raw, _ := json.Marshal(route["path"])
	want := `{"kind":"concat","parts":[{"key":"payments.route_prefix","kind":"config"},{"kind":"literal","value":"/payments"}]}`
	if string(raw) != want || route["method"] != "POST" {
		t.Errorf("symbolic route = %s", raw)
	}
	if !strings.Contains(fmt.Sprint(document["incomplete"]), "types") {
		t.Fatal("mixed body and header input must mark the type projection incomplete")
	}
	request := find("types", route["inputTypeId"].(string))
	requestFields := request["fields"].([]any)
	items := requestFields[0].(map[string]any)
	list := find("types", items["typeId"].(string))
	line := find("types", list["elementTypeId"].(string))
	if request["kind"] != "record" || len(requestFields) != 1 || items["name"] != "items" || list["kind"] != "list" ||
		line["fields"].([]any)[0].(map[string]any)["name"] != "amount" {
		t.Fatalf("wrong instantiated Huma body shape: request=%v list=%v line=%v", request, list, line)
	}
	fields := line["fields"].([]any)
	enum := find("types", fields[0].(map[string]any)["typeId"].(string))
	if enum["kind"] != "enum" || fmt.Sprint(enum["values"]) != "[city remote]" ||
		fields[1].(map[string]any)["nullable"] != true || fields[2].(map[string]any)["nullable"] != false {
		t.Fatalf("Huma enum or nullable overrides lost: %v %v", enum, fields)
	}

	tool := find("tools", "tool:payments/charge")
	if tool["operationId"] != route["operationId"] {
		t.Fatal("transports do not share the operation")
	}
	output := find("types", tool["outputTypeId"].(string))
	result := output["fields"].([]any)[0].(map[string]any)
	resultList := find("types", result["typeId"].(string))
	constraints := resultList["constraints"].(map[string]any)
	resultItem := find("types", resultList["elementTypeId"].(string))
	if output["evidence"] != "declared" || output["source"] == nil || result["nullable"] != false ||
		resultList["nullable"] == true || fmt.Sprint(constraints["minLength"]) != "1" || fmt.Sprint(constraints["maxLength"]) != "3" ||
		resultItem["representation"] != "integer" {
		t.Fatalf("explicit MCP output schema did not override the nullable Go slice: %v %v %v", output, resultList, resultItem)
	}
	if got := find("hosts", "host:mcp")["enabled"]; got != false {
		t.Errorf("MCP enabled = %v", got)
	}
	find("families", "family:payments/journal")
	find("requirements", "requirement:payments/Charger/provider/payments/outbound/Journal")
	find("requirements", "requirement:payments/charge/tool/payments/inbound/Charge")
	encoded, _ := json.Marshal(document["bindings"])
	if !strings.Contains(string(encoded), `{"requirementId":"requirement:payments/Charger/provider/payments/outbound/Journal","targetId":"family:payments/journal"}`) {
		t.Errorf("missing family binding: %s", encoded)
	}
	if item := find("ports", "port:payments/inbound/Charge"); item["visibility"] != "exported" {
		t.Errorf("exported port lost visibility: %v", item)
	}
	if len(document["diagnostics"].([]any)) != 0 {
		t.Fatalf("unexpected diagnostics: %v", document["diagnostics"])
	}
	if raw, _ := json.Marshal(tool["name"]); string(raw) != `{"kind":"literal","value":"charge_account"}` {
		t.Fatalf("MCP public name lost: %s", raw)
	}
	mcpPath := "internal/payments/adapters/inbound/mcp/charge.go"
	mcpSource, err := os.ReadFile(filepath.Join(application, mcpPath))
	if err != nil {
		t.Fatal(err)
	}
	write(mcpPath, strings.Replace(string(mcpSource), `"minItems":1`, `"contains":map[string]any{"type":"integer"}`, 1))
	unsupported, err := model.Inspect(application)
	if err != nil {
		t.Fatal(err)
	}
	diagnostics, _ := json.Marshal(unsupported["diagnostics"])
	tools, _ := json.Marshal(unsupported["tools"])
	if !strings.Contains(string(diagnostics), "cannot project explicit MCP output schema") || strings.Contains(string(tools), "outputTypeId") ||
		!strings.Contains(fmt.Sprint(unsupported["incomplete"]), "types") {
		t.Fatalf("unsupported schema must report uncertainty without a guessed type: %s %s", diagnostics, tools)
	}
	write(mcpPath, string(mcpSource))
	path := "internal/payments/adapters/inbound/httpapi/charge.go"
	original, err := os.ReadFile(filepath.Join(application, path))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ replacement, diagnostic string }{
		{`"operation:catalog/charge"`, "owned by the registering module"},
		{`fmt.Sprint("operation:payments/charge")`, "must be a nonempty constant string"},
		{`"operation:payments/../charge"`, "must be canonical"},
	} {
		modified := strings.Replace(string(original), `"operation:payments/charge"`, tc.replacement, 1)
		if strings.HasPrefix(tc.replacement, "fmt.") {
			modified = strings.Replace(modified, `"context"`, `"context"; "fmt"`, 1)
		}
		write(path, modified)
		if _, err := model.Inspect(application); err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
			t.Fatalf("invalid registration identity %s was accepted: %v", tc.replacement, err)
		}
	}

}
