package contracts

import (
	"fmt"
	"strings"

	"github.com/techsavvyash/groot/internal/heimdallmap"
	"github.com/techsavvyash/groot/internal/project"
)

func program(manifest project.Manifest, plan []entry, annotations string, protectedAccess bool, accessContract heimdallmap.Contract) string {
	var imports, calls strings.Builder
	aliases := make(map[string]string)
	settings := false
	for _, item := range plan {
		alias := aliases[item.pkg]
		if alias == "" {
			alias = fmt.Sprintf("registration%d", len(aliases))
			aliases[item.pkg] = alias
			fmt.Fprintf(&imports, "%s %q\n", alias, item.pkg)
		}
		function := alias + "." + item.name
		if item.receiver != "" {
			function = fmt.Sprintf("new(%s.%s).%s", alias, item.receiver, item.name)
		}
		args := make([]string, 0, len(item.args))
		for _, arg := range item.args {
			switch arg {
			case "http":
				args = append(args, "rt.HTTP")
			case "mcp":
				args = append(args, "rt.MCP")
			case "settings":
				args = append(args, "config.Snapshot{}")
				settings = true
			default:
				args = append(args, "nil")
			}
		}
		fmt.Fprintf(&calls, "%s(%s)\n", function, strings.Join(args, ","))
	}
	if settings {
		fmt.Fprintf(&imports, "config %q\n", runtimePath+"/config")
	}
	if protectedAccess {
		if len(accessContract.PublicOperations) == 0 && accessContract.CookieName == "" && accessContract.ResourceMetadata == "" {
			fmt.Fprintln(&calls, "groot.AnnotateAccess(rt)")
		} else {
			fmt.Fprintf(&calls, "groot.AnnotateAccessContract(rt,groot.AccessContract{PublicOperations:%#v,CookieName:%q,ResourceMetadata:%q})\n", accessContract.PublicOperations, accessContract.CookieName, accessContract.ResourceMetadata)
		}
	}
	if annotations != "" {
		fmt.Fprintf(&calls, "if err:=groot.AnnotateErrors(rt,%q);err!=nil{os.Exit(1)}\n", annotations)
	}
	return fmt.Sprintf(`package main
import (
 "context"
 "encoding/json"
 "os"
 "slices"
 "strings"
 "time"
 "github.com/danielgtaylor/huma/v2"
 "github.com/modelcontextprotocol/go-sdk/mcp"
 groot "github.com/techsavvyash/groot/runtimes/go"
 %s
)
func main(){
 rt,err:=groot.New(groot.Config{Name:%q,DisableHTTP:%t,DisableMCP:%t})
 if err!=nil{os.Exit(1)}
 %s
 spec:=rt.HTTP.OpenAPI()
 if spec.Paths==nil||%t{spec.Paths=map[string]*huma.PathItem{}}
 tools:=make([]*mcp.Tool,0)
 if %t {
  ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second)
  defer cancel()
  clientTransport,serverTransport:=mcp.NewInMemoryTransports()
  server,err:=rt.MCP.Connect(ctx,serverTransport,nil)
  if err!=nil{os.Exit(1)}
  defer server.Close()
  client,err:=mcp.NewClient(&mcp.Implementation{Name:"groot-contracts",Version:"1"},nil).Connect(ctx,clientTransport,nil)
  if err!=nil{os.Exit(1)}
  defer client.Close()
  for tool,err:=range client.Tools(ctx,nil){
   if err!=nil{os.Exit(1)}
   tools=append(tools,tool)
  }
  slices.SortFunc(tools,func(a,b *mcp.Tool)int{return strings.Compare(a.Name,b.Name)})
 }
 if err:=json.NewEncoder(os.Stdout).Encode(map[string]any{"openapi":spec,"tools":map[string]any{"tools":tools}});err!=nil{os.Exit(1)}
}
`, imports.String(), manifest.Name, !manifest.Transports.HTTP.Enabled, !manifest.Transports.MCP.Enabled, calls.String(), !manifest.Transports.HTTP.Enabled, manifest.Transports.MCP.Enabled)
}
