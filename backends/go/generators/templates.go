package scaffold

type source struct{ path, body string }

var service = []source{
	{"ports/inbound/SLUG.go", `package inbound
 import "context"
 type ACTION interface { Execute(context.Context,string)(string,error) }`},
	{"app/SLUG.go", `package app
 import "context"
 type ACTION struct{}
 func NewACTION()*ACTION{return &ACTION{}}
 func (*ACTION) Execute(ctx context.Context,value string)(string,error){
 // Replace this echo with the business rule.
 return value,ctx.Err()
 }`},
	{"app/SLUG_test.go", `package app
 import ("context";"testing")
 func TestACTION(t *testing.T){
 got,err:=NewACTION().Execute(context.Background(),"sample")
 if err!=nil||got!="sample"{t.Fatalf("got %q, %v",got,err)}
 }`},
}

var httpFiles = []source{
	{"adapters/inbound/httpapi/SLUG.go", `package httpapi
 import ("context";"net/http";"github.com/danielgtaylor/huma/v2";"FEATURE_PATHports/inbound")
 type ACTIONInput struct{Body struct{Value string ` + "\x60json:\"value\"\x60" + `}}
 type ACTIONOutput struct{Body struct{Result string ` + "\x60json:\"result\"\x60" + `}}
 func RegisterACTION(api huma.API,service inbound.ACTION){
 huma.Register(api,huma.Operation{OperationID:"TOOL_NAME",Method:http.MethodPost,Path:"/v1/FEATURE/SLUG",Metadata:map[string]any{"groot.dev/operationId":"operation:FEATURE/SLUG"}},
 func(ctx context.Context,input *ACTIONInput)(*ACTIONOutput,error){
 result,err:=service.Execute(ctx,input.Body.Value)
 if err!=nil{return nil,huma.Error500InternalServerError("Internal error")}
 output:=new(ACTIONOutput)
 output.Body.Result=result
 return output,nil
 })
 }`},
}
var mcpFiles = []source{
	{"adapters/inbound/mcp/SLUG.go", `package mcptools
 import ("context";"github.com/modelcontextprotocol/go-sdk/mcp";"FEATURE_PATHports/inbound")
 type ACTIONInput struct{Value string ` + "\x60json:\"value\"\x60" + `}
 type ACTIONOutput struct{Result string ` + "\x60json:\"result\"\x60" + `}
 func RegisterACTION(server *mcp.Server,service inbound.ACTION){
 mcp.AddTool(server,&mcp.Tool{Name:"TOOL_NAME",Description:"Run FEATURE SLUG",Meta:mcp.Meta{"groot.dev/operationId":"operation:FEATURE/SLUG"}},
 func(ctx context.Context,_ *mcp.CallToolRequest,input ACTIONInput)(*mcp.CallToolResult,ACTIONOutput,error){
 result,err:=service.Execute(ctx,input.Value)
 if err!=nil{return nil,ACTIONOutput{},err}
 return nil,ACTIONOutput{Result:result},nil
 })
 }`},
}
