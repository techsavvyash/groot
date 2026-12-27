package groot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
	"github.com/techsavvyash/groot/runtimes/go/telemetry"
)

func TestPublicFaultKindsAndDetails(t *testing.T) {
	missing := errors.New("private missing row")
	conflict := errors.New("private conflict")
	limit := errors.New("private discount limit")
	events := make(chan telemetry.Observation, 20)
	rt, err := groot.New(groot.Config{Name: "shop", Telemetry: telemetry.Options{
		Sink: func(event telemetry.Observation) { events <- event },
	}}, fault.Catalog{
		fault.Define(missing, "shop.missing", fault.NotFound, "Item not found"),
		fault.Define(conflict, "shop.conflict", fault.Conflict, "Item already exists"),
		fault.Define(limit, "shop.limit", fault.PreconditionFailed, "Discount exceeds limit", fault.Details{"limit": "integer"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	type input struct {
		Choice string `path:"choice"`
	}
	failure := func(choice string) error {
		switch choice {
		case "missing":
			return missing
		case "conflict":
			return conflict
		case "limit":
			return fmt.Errorf("private cause: %w", fault.WithDetails(limit, map[string]any{"limit": 25}))
		case "no-details":
			return limit
		case "bad":
			return fault.WithDetails(limit, map[string]any{"limit": "private invalid value", "privateUnknown": true})
		default:
			return errors.New("private unexpected failure")
		}
	}
	huma.Register(rt.HTTP, huma.Operation{Method: http.MethodGet, Path: "/shop/{choice}", Errors: []int{404, 409, 412}}, func(ctx context.Context, in *input) (*struct{}, error) {
		return nil, httpx.Public(ctx, failure(in.Choice), missing, conflict, limit)
	})
	type toolInput struct {
		Choice string `json:"choice"`
	}
	mcp.AddTool(rt.MCP, &mcp.Tool{Name: "shop_select"}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInput) (*mcp.CallToolResult, struct{}, error) {
		if in.Choice == "fake" {
			return &mcp.CallToolResult{IsError: true, Meta: mcp.Meta{mcpx.CodeKey: "shop.limit", mcpx.DetailsKey: map[string]any{"limit": 100}}, Content: []mcp.Content{&mcp.TextContent{Text: "private forged content"}}}, struct{}{}, nil
		}
		result := mcpx.Public(ctx, failure(in.Choice), missing, conflict, limit)
		if in.Choice == "limit" {
			result.Meta[mcpx.DetailsKey] = map[string]any{"limit": 100, "privateUnknown": "private"}
			result.Content = []mcp.Content{&mcp.TextContent{Text: "private overwritten error"}}
		}
		return result, struct{}{}, nil
	})
	openapi := rt.HTTP.OpenAPI()
	schema := openapi.Components.Schemas.Map()["PublicError"]
	if schema == nil || schema.Properties["details"] == nil || schema.Properties["fields"] == nil ||
		openapi.Paths["/shop/{choice}"].Get.Responses["412"].Content["application/json"] == nil {
		t.Fatalf("unexpected OpenAPI fault contract: %+v", schema)
	}
	// The native process-wide default is unchanged for other Huma hosts.
	if _, ok := huma.NewError(409, "native").(*huma.ErrorModel); !ok {
		t.Fatal("a Groot host changed Huma's process-wide error constructor")
	}
	tool := connectFaultTool(t, rt)
	for _, tc := range []struct {
		choice  string
		code    string
		status  int
		details bool
	}{
		{"missing", "shop.missing", http.StatusNotFound, false},
		{"conflict", "shop.conflict", http.StatusConflict, false},
		{"limit", "shop.limit", http.StatusPreconditionFailed, true},
		{"no-details", "groot.internal", http.StatusInternalServerError, false},
		{"bad", "groot.internal", http.StatusInternalServerError, false},
	} {
		t.Run(tc.choice, func(t *testing.T) {
			w := httptest.NewRecorder()
			rt.ServeHTTP(w, localRequest(http.MethodGet, "/shop/"+tc.choice, nil))
			var body httpx.PublicError
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != tc.status || body.Code != tc.code || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("unexpected HTTP error: %d %s %v", w.Code, w.Body, err)
			}
			result, err := tool.CallTool(t.Context(), &mcp.CallToolParams{Name: "shop_select", Arguments: map[string]any{"choice": tc.choice}})
			encoded, _ := json.Marshal(result)
			if err != nil || !result.IsError || result.Meta[mcpx.CodeKey] != tc.code || strings.Contains(string(encoded), "private") {
				t.Fatalf("unexpected MCP error: %s %v", encoded, err)
			}
			var details map[string]any
			if tc.details {
				details = map[string]any{"limit": float64(25)}
			}
			toolDetails, _ := result.Meta[mcpx.DetailsKey].(map[string]any)
			if !reflect.DeepEqual(body.Details, details) || !reflect.DeepEqual(toolDetails, details) {
				t.Fatalf("unexpected details: HTTP %v, MCP %v", body.Details, toolDetails)
			}
			outcome := telemetry.Rejected
			if tc.status >= 500 {
				outcome = telemetry.Failed
			}
			for _, transport := range []string{"http", "mcp"} {
				select {
				case event := <-events:
					if event.Outcome != outcome || event.Code != tc.code || event.Transport != transport {
						t.Fatalf("unexpected observation: %+v", event)
					}
				case <-time.After(time.Second):
					t.Fatal("missing fault observation")
				}
			}
		})
	}
	result, err := tool.CallTool(t.Context(), &mcp.CallToolParams{Name: "shop_select", Arguments: map[string]any{"choice": "fake"}})
	if err != nil || !result.IsError || result.Meta[mcpx.CodeKey] != "groot.tool_failed" || result.Meta[mcpx.DetailsKey] != nil {
		t.Fatalf("unexpected forged failure response: %+v %v", result, err)
	}
}

func TestOpenAPIRequiresDetailsForDeclaredFaults(t *testing.T) {
	rt := newRuntime(t)
	const operationID = "applyDiscount"
	huma.Register(rt.HTTP, huma.Operation{
		Method: http.MethodPost, Path: "/discount", OperationID: operationID,
		Errors: []int{400, 409, 412, 503},
	}, func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })
	api := rt.HTTP.OpenAPI()
	operation := api.Paths["/discount"].Post
	undetailed := operation.Responses["409"]
	validation := &huma.Schema{
		Type: "object", Required: []string{"code", "message"}, AdditionalProperties: false,
		Properties: map[string]*huma.Schema{
			"code": {Type: "string"}, "message": {Type: "string"},
			"fields": {Type: "array", Items: &huma.Schema{
				Type: "object", Required: []string{"path", "message"},
				Properties: map[string]*huma.Schema{"path": {Type: "string"}, "message": {Type: "string"}},
			}},
		},
	}
	accessFailure := &huma.Schema{
		Type: "object", Required: []string{"code", "message"},
		Properties: map[string]*huma.Schema{"code": {Type: "string"}, "message": {Type: "string"}},
	}
	header := &huma.Param{Schema: &huma.Schema{Type: "integer"}}
	native := &huma.Response{
		Description: "Native request error", Headers: map[string]*huma.Param{"Retry-After": header},
		Content: map[string]*huma.MediaType{
			"application/json": {Schema: validation}, "text/plain": {Schema: &huma.Schema{Type: "string"}},
		},
	}
	api.Components.Responses = map[string]*huma.Response{"NativeFailure": native}
	operation.Responses["400"] = &huma.Response{Ref: "#/components/responses/NativeFailure"}
	operation.Responses["503"].Content["application/json"].Schema = accessFailure

	failures := []fault.PublicContract{
		{Code: "shop.price_range", Kind: fault.Invalid, Message: "Price outside range", Status: 400,
			Details: fault.Details{"limit": "integer", "estimated": "number", "fixed": "boolean", "currency": "string"}},
		{Code: "shop.invalid_discount", Kind: fault.Invalid, Message: "Invalid discount", Status: 400,
			Details: fault.Details{"discount": "integer"}},
		{Code: "shop.invalid_choice", Kind: fault.Invalid, Message: "Invalid choice", Status: 400},
		{Code: "shop.conflict", Kind: fault.Conflict, Message: "Discount already applied", Status: 409},
		{Code: "shop.limit", Kind: fault.PreconditionFailed, Message: "Discount exceeds limit", Status: 412,
			Details: fault.Details{"amount": "integer"}},
		{Code: "shop.lag", Kind: fault.Unavailable, Message: "Catalog unavailable", Status: 503,
			Details: fault.Details{"waitSeconds": "integer"}},
	}
	encoded, err := json.Marshal([]fault.OperationContract{{OperationID: operationID, Errors: failures}})
	if err != nil {
		t.Fatal(err)
	}
	if err := groot.AnnotateErrors(rt, string(encoded)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(operation.Extensions["x-groot-errors"], failures) || operation.Responses["409"] != undetailed {
		t.Fatal("annotation changed the existing error catalog or unrelated response")
	}
	response := operation.Responses["400"]
	if response.Headers["Retry-After"] != header || response.Description != native.Description ||
		response.Content["text/plain"] != native.Content["text/plain"] || native.Content["application/json"].Schema != validation {
		t.Fatal("annotation changed native response metadata or its shared component")
	}

	validators := map[string]*jsonschema.Resolved{}
	for _, status := range []string{"400", "412", "503"} {
		responseSchema, err := json.Marshal(operation.Responses[status].Content["application/json"].Schema)
		if err != nil {
			t.Fatal(err)
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(responseSchema, &schema); err != nil {
			t.Fatal(err)
		}
		validators[status], err = schema.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		status, payload string
		valid           bool
	}{
		{"400", `{"code":"shop.price_range","message":"Price outside range","details":{"limit":25,"estimated":11.5,"fixed":true,"currency":"USD"}}`, true},
		{"400", `{"code":"shop.price_range","message":"Price outside range"}`, false},
		{"400", `{"code":"shop.price_range","message":"Price outside range","details":{"limit":25,"estimated":11.5,"fixed":true}}`, false},
		{"400", `{"code":"shop.price_range","message":"Price outside range","details":{"limit":25,"estimated":"11.5","fixed":true,"currency":"USD"}}`, false},
		{"400", `{"code":"shop.invalid_discount","message":"Invalid discount","details":{"discount":25}}`, true},
		{"400", `{"code":"shop.invalid_discount","message":"Invalid discount","details":{"discount":25,"limit":25}}`, false},
		{"400", `{"code":"shop.invalid_choice","message":"Invalid choice"}`, true},
		{"400", `{"code":"groot.invalid_request","message":"Invalid request","fields":[{"path":"amount","message":"Invalid value"}]}`, true},
		{"412", `{"code":"shop.limit","message":"Discount exceeds limit","details":{"amount":25}}`, true},
		{"412", `{"code":"shop.limit","message":"Discount exceeds limit","details":{"amount":2.5}}`, false},
		{"503", `{"code":"groot.access_unavailable","message":"Access verification unavailable"}`, true},
		{"503", `{"code":"shop.lag","message":"Catalog unavailable","details":{"waitSeconds":2}}`, true},
		{"503", `{"code":"shop.lag","message":"Catalog unavailable"}`, false},
	} {
		var body any
		if err := json.Unmarshal([]byte(tc.payload), &body); err != nil {
			t.Fatal(err)
		}
		if err := validators[tc.status].Validate(body); (err == nil) != tc.valid {
			t.Errorf("response %s payload %s, validation error %v, expected valid %t", tc.status, tc.payload, err, tc.valid)
		}
	}
}

func TestPublicValidationFields(t *testing.T) {
	type line struct {
		Price int `json:"price" minimum:"0"`
	}
	type checkout struct {
		Items []line `json:"items"`
	}
	type input struct {
		Quantity int `query:"quantity" required:"true"`
		Body     checkout
	}
	rt := newRuntime(t)
	huma.Post(rt.HTTP, "/checkout", func(_ context.Context, in *input) (*struct{}, error) {
		return nil, nil
	})
	mcp.AddTool(rt.MCP, &mcp.Tool{Name: "checkout"}, func(_ context.Context, _ *mcp.CallToolRequest, in checkout) (*mcp.CallToolResult, struct{}, error) {
		return nil, struct{}{}, nil
	})
	tool := connectFaultTool(t, rt)
	for _, tc := range []struct {
		body   string
		query  string
		status int
		fields []string
		mcp    bool
	}{
		{`{"items":[{"price":"private-value","private-key":"private"}]}`, "?quantity=1", 422, []string{"items[0].price"}, true},
		{`{"items":[{}]}`, "?quantity=1", 422, []string{"items[0].price"}, true},
		{`{"private-key":"private"}`, "?quantity=1", 422, []string{"items"}, true},
		{`{"items":[{"price":-2}]}`, "?quantity=private-value", 422, []string{"items[0].price", "quantity"}, false},
		{`{"items":[{"price":2}]}`, "", 422, []string{"quantity"}, false},
		{`{"items": private-value}`, "?quantity=1", 400, nil, false},
	} {
		t.Run(tc.body+tc.query, func(t *testing.T) {
			var want []fault.FieldIssue
			for _, path := range tc.fields {
				want = append(want, fault.FieldIssue{Path: path, Message: "Invalid value"})
			}
			w := httptest.NewRecorder()
			request := localRequest(http.MethodPost, "/checkout"+tc.query, strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			rt.ServeHTTP(w, request)
			var body httpx.PublicError
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != tc.status || body.Code != "groot.invalid_request" ||
				!reflect.DeepEqual(body.Fields, want) || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("unexpected HTTP validation: %d %s %v", w.Code, w.Body, err)
			}
			if tc.mcp {
				result, err := tool.CallTool(t.Context(), &mcp.CallToolParams{Name: "checkout", Arguments: json.RawMessage(tc.body)})
				if err != nil || !result.IsError || result.Meta[mcpx.CodeKey] != "groot.invalid_request" {
					t.Fatalf("unexpected MCP validation: %+v %v", result, err)
				}
				fields, _ := json.Marshal(result.Meta[mcpx.FieldsKey])
				var got []fault.FieldIssue
				if err := json.Unmarshal(fields, &got); err != nil || !reflect.DeepEqual(got, want) || strings.Contains(string(fields), "private") {
					t.Fatalf("unexpected MCP validation fields: %s %v", fields, err)
				}
			}
		})
	}
}

func TestPublicMultipartValidationFields(t *testing.T) {
	type document struct {
		Price int `json:"price"`
	}
	type form struct {
		Document document      `form:"document" contentType:"application/json" required:"true"`
		File     huma.FormFile `form:"receipt" contentType:"text/plain" required:"true"`
	}
	type input struct {
		RawBody huma.MultipartFormFiles[form]
	}
	rt := newRuntime(t)
	huma.Post(rt.HTTP, "/receipt", func(_ context.Context, _ *input) (*struct{}, error) {
		t.Error("invalid form reached the handler")
		return nil, nil
	})
	for _, tc := range []struct {
		path     string
		document string
		hasFile  bool
	}{
		{"document.price", `{"price":"private-value","private-field":"private-value"}`, true},
		{"receipt", `{"price":3}`, false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var buffer bytes.Buffer
			formWriter := multipart.NewWriter(&buffer)
			if err := formWriter.WriteField("document", tc.document); err != nil {
				t.Fatal(err)
			}
			if tc.hasFile {
				part, err := formWriter.CreatePart(textproto.MIMEHeader{
					"Content-Type":        {"text/plain"},
					"Content-Disposition": {`form-data; name="receipt"; filename="receipt.txt"`},
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := part.Write([]byte("receipt")); err != nil {
					t.Fatal(err)
				}
			}
			if err := formWriter.Close(); err != nil {
				t.Fatal(err)
			}
			request := localRequest(http.MethodPost, "/receipt", &buffer)
			request.Header.Set("Content-Type", formWriter.FormDataContentType())
			writer := httptest.NewRecorder()
			rt.ServeHTTP(writer, request)
			var body httpx.PublicError
			want := []fault.FieldIssue{{Path: tc.path, Message: "Invalid value"}}
			if err := json.Unmarshal(writer.Body.Bytes(), &body); err != nil || writer.Code != 422 || body.Code != "groot.invalid_request" ||
				!reflect.DeepEqual(body.Fields, want) || strings.Contains(writer.Body.String(), "private") {
				t.Fatalf("unexpected multipart validation: %d %s %v", writer.Code, writer.Body, err)
			}
		})
	}
}

func connectFaultTool(t *testing.T, rt *groot.Runtime) *mcp.ClientSession {
	t.Helper()
	server := httptest.NewServer(rt)
	t.Cleanup(server.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}
