package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfiguredFamilyInjector(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and tests a generated Wire application")
	}
	root, err := filepath.Abs("../../..")
	must(t, err)
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	must(t, New("shipping", "", root))
	t.Chdir("shipping")
	for _, kind := range []string{"service", "http", "mcp"} {
		must(t, Generate(kind, "shipping/quote"))
	}
	const feature = "internal/shipping/"
	const pkg = "example.com/shipping/internal/shipping/"
	const adapter = feature + "adapters/outbound/storage/"
	must(t, write(feature+"config.go", `package feature
import c "`+runtimeModule+`/config"
var Choice = c.Provider[any]("storage.provider", c.Values("memory","postgres","archive"), c.Default("memory"))
var Config = c.Group("shipping", Choice)
`))
	must(t, write(feature+"ports/outbound/storage.go", `package outbound
type Writer interface{ WriteID() *string }
type Reader interface{ ReadID() *string }
type Audit interface{ AuditID() *string }
type Pool interface{ Open() bool }
`))
	must(t, write(adapter+"storage.go", `package storage
import (
	"errors"
	"os"
	c "`+runtimeModule+`/config"
	"`+pkg+`ports/outbound"
)
var Dsn = c.Secret("dsn", c.Required())
var Config = c.Group("postgres", Dsn)
var Events []string

type Audit struct{ value string }
func (a *Audit) AuditID() *string { return &a.value }
func NewAudit() (*Audit, func()) {
	Events = append(Events, "audit+")
	return &Audit{"audit"}, func(){ Events=append(Events,"audit-") }
}

type Memory struct{ value string }
func (m *Memory) WriteID() *string { return &m.value }
func (m *Memory) ReadID() *string { return &m.value }
func NewMemory(outbound.Audit) (*Memory, func()) {
	Events=append(Events,"memory+")
	return &Memory{"memory"},func(){Events=append(Events,"memory-")}
}

// This candidate returns the same native Go type as NewMemory.
func NewArchive(a outbound.Audit) (*Memory,func(),error) {
    Events=append(Events,"archive+")
    return &Memory{"archive"},func(){Events=append(Events,"archive-")},nil
}
type Pool struct{}
func (*Pool) Open() bool{return true}
func NewPool(a outbound.Audit)(*Pool,func()){
    Events=append(Events,"pool+")
    return &Pool{},func(){Events=append(Events,"pool-")}
}
type Postgres struct{ value string }
func (p *Postgres) WriteID() *string { return &p.value }
func (p *Postgres) ReadID() *string { return &p.value }
func NewPostgres(_ outbound.Audit, _ outbound.Pool, snapshot c.Snapshot) (*Postgres, func(),error) {
	Events=append(Events, "postgres+")
	if os.Getenv("GROOT_TEST_FAIL_POSTGRES")=="1" { return nil,nil,errors.New(Dsn.Get(snapshot)) }
	return &Postgres{"postgres"},func(){Events=append(Events,"postgres-")},nil
}
`))
	must(t, os.WriteFile(feature+"module.go", []byte(`package feature
import (
	groot "`+runtimeModule+`"
	"`+pkg+`adapters/outbound/storage"
  httpapi "`+pkg+`adapters/inbound/httpapi"
  mcptools "`+pkg+`adapters/inbound/mcp"
	"`+pkg+`ports/outbound"
)
var Module = groot.Module{Name:"shipping",Services:Services,HTTP:groot.HTTP(httpapi.RegisterQuote),MCP:groot.MCP(mcptools.RegisterQuote),Families:[]groot.ProviderFamily{
	groot.Family("repository").
		As(groot.Port[outbound.Writer](),groot.Port[outbound.Reader]()).
		Providers(groot.Provide(storage.NewArchive).Named("archive"),groot.Provide(storage.NewMemory).Named("memory"),groot.Provide(storage.NewPostgres).Named("postgres").Config(storage.Config)).
		Select(Choice),
}}
`), 0644))
	must(t, os.WriteFile(feature+"services.go", []byte(`package feature
import (
	groot "`+runtimeModule+`"
	"`+pkg+`adapters/outbound/storage"
	"`+pkg+`app"
	"`+pkg+`ports/inbound"
	"`+pkg+`ports/outbound"
)
var Services = groot.Services(
	groot.Provide(app.NewQuote).As(groot.Port[inbound.Quote]()),
	groot.Provide(storage.NewAudit).As(groot.Port[outbound.Audit]()),
	groot.Provide(storage.NewPool).As(groot.Port[outbound.Pool]()),
)
`), 0644))
	must(t, os.WriteFile(feature+"app/quote.go", []byte(`package app
import (
	"context"
	"errors"
	"`+pkg+`ports/outbound"
)
type Quote struct{ value string }
func NewQuote(writer outbound.Writer, reader outbound.Reader, _ outbound.Audit) (*Quote,error) {
	if writer.WriteID() != reader.ReadID() { return nil,errors.New("ports were acquired independently") }
	return &Quote{*writer.WriteID()},nil
}
func (q *Quote) Execute(context.Context,string)(string,error){return q.value,nil}
`), 0644))
	must(t, os.Remove(feature+"app/quote_test.go"))
	must(t, write("cmd/service/startup_test.go", `package main
import (
	"net/http/httptest"
	"strings"
	"testing"
	groot "`+runtimeModule+`"
	"`+pkg+`adapters/outbound/storage"
)
func TestStartup(t *testing.T) {
	t.Setenv("GROOT_ENV","production")
	t.Setenv("GROOT_POSTGRES__DSN","")
	t.Setenv("GROOT_TEST_FAIL_POSTGRES","0")
	t.Setenv("GROOT_SHIPPING__STORAGE__PROVIDER","postgres")
	if _,cleanup,err:=buildApp(groot.Config{DisableHTTP:true,DisableMCP:true});err!=nil {
		t.Fatalf("disabled roots required an inactive candidate's credential: %v",err)
	}else if cleanup!=nil {cleanup()}
	if len(storage.Events)!=0{t.Fatalf("disabled roots acquired resources: %v",storage.Events)}
	for _, test := range []struct{
		provider, secret, fail, events string
	}{
		{"memory", "", "", "audit+,memory+,memory-,audit-"},
		{"archive", "", "", "audit+,archive+,archive-,audit-"},
		{"invalid", "", "expected one of the declared values", ""},
		{"postgres", "", "postgres.dsn", ""},
		{"postgres","fixture-private-credential","","audit+,pool+,postgres+,postgres-,pool-,audit-"},
		{"postgres","fixture-private-credential","provider acquisition failed","audit+,pool+,postgres+,pool-,audit-"},
	} {
		t.Setenv("GROOT_SHIPPING__STORAGE__PROVIDER",test.provider)
		t.Setenv("GROOT_POSTGRES__DSN",test.secret)
		if strings.Contains(test.fail,"acquisition"){t.Setenv("GROOT_TEST_FAIL_POSTGRES","1")}
		storage.Events=nil
		rt,cleanup,err:=buildApp(groot.Config{})
		if test.fail!="" {
			if err==nil || !strings.Contains(err.Error(),test.fail) || strings.Contains(err.Error(),"fixture-private-credential"){
				t.Fatalf("invalid startup error: %v",err)
			}
		} else {
			if err!=nil {t.Fatal(err)}
			w:=httptest.NewRecorder()
			req:=httptest.NewRequest("POST","http://127.0.0.1/v1/shipping/quote",strings.NewReader("{\"value\":\"hello\"}"))
			req.RemoteAddr="127.0.0.1:1234"
			req.Header.Set("Content-Type","application/json")
			rt.ServeHTTP(w,req)
			if w.Code!=200 || !strings.Contains(w.Body.String(),test.provider){t.Fatalf("endpoint: %d %s",w.Code,w.Body)}
			cleanup()
		}
		if got:=strings.Join(storage.Events,",");got!=test.events {t.Errorf("events = %s, want %s",got,test.events)}
	}
}
`))
	must(t, Injector(".", true))
	must(t, Injector(".", false))
	for _, args := range [][]string{
		{"tool", "wire", "gen", "-generate_command=go tool wire", "./cmd/service"},
		{"test", "./..."},
	} {
		cmd := exec.CommandContext(t.Context(), "go", args...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, output)
		}
	}
}
