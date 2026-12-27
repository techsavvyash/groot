package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/contracts"
)

func TestTypedTransportGeneration(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a native Go service with typed generated handlers")
	}
	framework, err := filepath.Abs("../../..")
	must(t, err)
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	must(t, New("books", "", framework))
	t.Chdir("books")
	must(t, GenerateAt(".", "module", "invoices", "--layout", "split"))
	const feature = "internal/invoices/"
	const pkg = "example.com/books/" + feature
	must(t, write(feature+"ports/inbound/ports.go", `package inbound
import (
 "context"
 "example.com/books/internal/invoices/domain"
)
type Preview interface { Calculate(quantity, unitPaise int64) (domain.Totals, error) }
type PlanLister interface { Counts(context.Context) ([]int64, error) }
type PlanSplitter interface { Split(ctx context.Context, total, count int64) ([]int64, error) }
type Ambiguous interface { First() int64; Second() int64 }
type Unsafe interface { Unsafe() map[string]string }
type Classified interface { Classified() domain.Redacted }
`))
	must(t, write(feature+"domain/totals.go", `package domain
type Totals struct { Subtotal, Discount, Total int64; SecretToken string; Ignored string `+"\x60"+`json:"-"`+"\x60"+`; note string }
type Redacted string
func (Redacted) MarshalJSON() ([]byte,error) { return []byte("\"redacted\""),nil }
`))
	must(t, write(feature+"app/plans.go", `package app
import (
 "context"
 "errors"
 "example.com/books/internal/invoices/domain"
)
type Plans struct{}
func NewPlans() *Plans { return &Plans{} }
func (*Plans) Calculate(quantity, unitPaise int64) (domain.Totals, error) {
 if quantity < 1 { return domain.Totals{},errors.New("private computation failed") }
 subtotal:=quantity*unitPaise; discount:=subtotal/20
 return domain.Totals{Subtotal:subtotal,Discount:discount,Total:subtotal-discount,SecretToken:"private-token",Ignored:"hidden"},nil
}
func (*Plans) Counts(context.Context) ([]int64,error) { return []int64{1,3},nil }
func (*Plans) Split(_ context.Context,total,count int64) ([]int64,error) {
 if count!=3 { return nil,errors.New("private count unavailable") }
 return []int64{total/count+total%count,total/count,total/count},nil
}
func (*Plans) First() int64 { return 1 }
func (*Plans) Second() int64 {return 2}
func (*Plans) Unsafe() map[string]string {return nil}
func (*Plans) Classified() domain.Redacted {return ""}
`))
	must(t, os.Remove(feature+"services.go"))
	must(t, write(feature+"services.go", `package feature
import (
 "example.com/books/internal/invoices/app"
 "example.com/books/internal/invoices/ports/inbound"
 groot "`+runtimeModule+`"
)
var Services = groot.Services(groot.Provide(app.NewPlans).As(
 groot.Port[inbound.Preview](),groot.Port[inbound.PlanLister](),groot.Port[inbound.PlanSplitter](),
 groot.Port[inbound.Ambiguous](),groot.Port[inbound.Unsafe](),groot.Port[inbound.Classified](),
))
`))
	for _, entry := range []struct{ kind, directory, packageName string }{{"http", "httpapi", "httpapi"}, {"mcp", "mcp", "mcptools"}} {
		dir := feature + "adapters/inbound/" + entry.directory + "/"
		must(t, write(dir+"custom.go", "package "+entry.packageName+"\n"+`
import "`+pkg+`ports/inbound"
type InvoicesController struct { calculate inbound.Preview }
func NewInvoicesController(preview inbound.Preview) *InvoicesController { return &InvoicesController{calculate:preview} }
`))
		preview := []string{"--uses", "Preview", "--controller", "Invoices"}
		plans := []string{"--uses", "PlanLister"}
		if entry.kind == "http" {
			plans = append(plans, "--method", "GET")
		}
		must(t, GenerateAt(".", entry.kind, "invoices/preview", preview...))
		must(t, GenerateAt(".", entry.kind, "invoices/list-plans", plans...))
		must(t, GenerateAt(".", entry.kind, "invoices/split", "--uses", "PlanSplitter"))
		for _, negative := range []struct{ port, diagnostic string }{
			{"Ambiguous", "exactly one exported method"}, {"Unsafe", "JSON scalar, record, array or slice"},
			{"Classified", "payloads with custom serialization"},
			{"Preview,PlanLister", "one explicit --uses port"},
		} {
			before := readGenerated(t, feature+"module.go")
			err := GenerateAt(".", entry.kind, "invoices/refuse", "--uses", negative.port)
			if err == nil || !strings.Contains(err.Error(), negative.diagnostic) {
				t.Fatalf("wanted diagnostic %q, got %v", negative.diagnostic, err)
			}
			if _, err := os.Stat(dir + "refuse.go"); !os.IsNotExist(err) || before != readGenerated(t, feature+"module.go") {
				t.Fatal("failed typed generation made partial edits")
			}
		}
	}
	must(t, write("cmd/service/typed_test.go", typedTransportLiveTest))
	must(t, Injector(".", true))
	for _, args := range [][]string{{"tool", "wire", "gen", "-generate_command=go tool wire", "./cmd/service"}, {"test", "./..."}} {
		if output, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, output)
		}
	}
	api, tools, err := contracts.Export(".")
	must(t, err)
	for _, doc := range [][]byte{api, tools} {
		if strings.Contains(string(doc), "secret_token") || strings.Contains(string(doc), "ignored") ||
			!strings.Contains(string(doc), `"unit_paise"`) || !strings.Contains(string(doc), `"subtotal"`) {
			t.Fatalf("unexpected typed contract schema: %s", doc)
		}
	}
}

const typedTransportLiveTest = `package main
import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "reflect"
 "strings"
 "testing"
 "time"

 "github.com/modelcontextprotocol/go-sdk/mcp"
 groot "github.com/techsavvyash/groot/runtimes/go"
)
func TestGeneratedTransports(t *testing.T) {
 runtime,cleanup,err:=buildApp(groot.Config{Name:"books"})
 if err!=nil { t.Fatal(err) }; defer cleanup()
 server:=httptest.NewServer(runtime); defer server.Close()
 ctx,cancel:=context.WithTimeout(t.Context(),5*time.Second); defer cancel()
 client:=mcp.NewClient(&mcp.Implementation{Name:"test",Version:"1"},nil)
 session,err:=client.Connect(ctx,&mcp.StreamableClientTransport{Endpoint:server.URL+"/mcp"},nil)
 if err!=nil {t.Fatal(err)}; defer session.Close()
 decode:=func(raw []byte) any {t.Helper();var result any;if err:=json.Unmarshal(raw,&result);err!=nil {t.Fatal(err)};return result}
 for _,tc:=range []struct{name,method,input,output string}{
  {"preview","POST",` + "`" + `{"quantity":12,"unit_paise":10000}` + "`" + `,` + "`" + `{"result":{"subtotal":120000,"discount":6000,"total":114000}}` + "`" + `},
  {"list-plans","GET","",` + "`" + `{"result":[1,3]}` + "`" + `},
  {"split","POST",` + "`" + `{"total":100,"count":3}` + "`" + `,` + "`" + `{"result":[34,33,33]}` + "`" + `},
 } {
  request:=httptest.NewRequest(tc.method,"/v1/invoices/"+tc.name,strings.NewReader(tc.input))
  request.RemoteAddr="127.0.0.1:4321";request.Host="127.0.0.1"
  if tc.input!="" {request.Header.Set("Content-Type","application/json")}
  writer:=httptest.NewRecorder();runtime.ServeHTTP(writer,request)
  if writer.Code!=200 || !reflect.DeepEqual(decode(writer.Body.Bytes()),decode([]byte(tc.output))) {t.Fatalf("HTTP %s: %d %s",tc.name,writer.Code,writer.Body)}
  var args any=map[string]any{}
  if tc.input!="" {args=decode([]byte(tc.input))}
  reply,err:=session.CallTool(ctx,&mcp.CallToolParams{Name:"invoices_"+strings.ReplaceAll(tc.name,"-","_"),Arguments:args})
  if err!=nil || reply==nil || reply.IsError {t.Fatalf("MCP %s: %+v %v",tc.name,reply,err)}
  payload,err:=json.Marshal(reply.StructuredContent)
  if err!=nil || !reflect.DeepEqual(decode(payload),decode([]byte(tc.output))) {t.Fatalf("MCP %s: %s %v",tc.name,payload,err)}
 }
 request:=httptest.NewRequest("POST","/v1/invoices/preview",strings.NewReader(` + "`" + `{"quantity":0,"unit_paise":10000}` + "`" + `))
 request.RemoteAddr="127.0.0.1:4321"; request.Host="127.0.0.1"; request.Header.Set("Content-Type","application/json")
 writer:=httptest.NewRecorder();runtime.ServeHTTP(writer,request)
 if writer.Code!=500 || strings.Contains(writer.Body.String(),"private") {t.Fatalf("unredacted HTTP failure: %d %s",writer.Code,writer.Body)}
 reply,err:=session.CallTool(ctx,&mcp.CallToolParams{Name:"invoices_split",Arguments:map[string]int64{"total":100,"count":2}})
 raw,_:=json.Marshal(reply)
 if err!=nil || !reply.IsError || reply.Meta["groot.dev/code"]!="groot.internal" || strings.Contains(string(raw),"private") {t.Fatalf("unsafe MCP failure: %s %v",raw,err)}
}
`
