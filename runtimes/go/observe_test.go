package groot_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
	"github.com/techsavvyash/groot/runtimes/go/telemetry"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestOperationTelemetry(t *testing.T) {
	const private = "private-input-and-provider-cause"
	const operation = "operation:shipping/quote"
	manual := sdkmetric.NewManualReader()
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithReader(manual))
	defer meters.Shutdown(context.Background())
	exporter := tracetest.NewInMemoryExporter()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	defer tracer.Shutdown(context.Background())

	var mutex sync.Mutex
	var seen []telemetry.Observation
	invalid := errors.New("bad value")
	rt, err := groot.New(groot.Config{Name: "Shipping", Telemetry: telemetry.Options{
		MeterProvider: meters, TracerProvider: tracer,
		Sink: func(event telemetry.Observation) { mutex.Lock(); defer mutex.Unlock(); seen = append(seen, event) },
	}}, fault.Catalog{fault.Define(invalid, "shipping.invalid", fault.Invalid, "Quote invalid")})
	if err != nil {
		t.Fatal(err)
	}
	type args struct {
		Value int `json:"value"`
	}
	type input struct{ Body args }
	huma.Register(rt.HTTP, huma.Operation{
		OperationID: "quote", Method: "POST", Path: "/quote", Metadata: map[string]any{"groot.dev/operationId": operation},
	}, func(ctx context.Context, input *input) (*struct{}, error) {
		switch input.Body.Value {
		case 1:
			return nil, httpx.Public(ctx, fmt.Errorf("%s: %w", private, invalid), invalid)
		case 2:
			return nil, errors.New(private)
		case 3:
			panic(private)
		}
		// A recovered retry only contributes the successful outer operation.
		return &struct{}{}, nil
	})
	mcp.AddTool(rt.MCP, &mcp.Tool{Name: "quote", Meta: mcp.Meta{"groot.dev/operationId": operation}},
		func(ctx context.Context, _ *mcp.CallToolRequest, input args) (*mcp.CallToolResult, struct{}, error) {
			switch input.Value {
			case 1:
				return mcpx.Public(ctx, fmt.Errorf("%s: %w", private, invalid), invalid), struct{}{}, nil
			case 2:
				return nil, struct{}{}, errors.New(private)
			case 3:
				panic(private)
			}
			return nil, struct{}{}, nil
		})
	for _, test := range []struct {
		body   string
		status int
	}{
		{`{"value":0}`, 204}, {`{"value":1}`, 400}, {`{"value":2}`, 500}, {`{"value":3}`, 500}, {`{"value":"` + private + `"}`, 422},
	} {
		request := localRequest(http.MethodPost, "/quote", strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, request)
		if w.Code != test.status || strings.Contains(w.Body.String(), private) {
			t.Fatalf("invalid HTTP response: %d %s", w.Code, w.Body)
		}
	}
	server := httptest.NewServer(rt)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, test := range []struct {
		value any
		code  string
	}{
		{0, ""}, {1, "shipping.invalid"}, {2, "groot.tool_failed"}, {3, "groot.internal"}, {private, "groot.invalid_request"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "quote", Arguments: map[string]any{"value": test.value}})
		if err != nil || result.IsError != (test.code != "") || fmt.Sprint(result.Meta[mcpx.CodeKey]) != metaCode(test.code) || strings.Contains(fmt.Sprintf("%+v", result), private) {
			t.Fatalf("invalid MCP response for %v: %+v %v", test.value, result, err)
		}
	}
	_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: private, Arguments: map[string]any{"value": private}})
	var rpc *jsonrpc.Error
	if !errors.As(err, &rpc) || rpc.Code != jsonrpc.CodeInvalidParams || rpc.Message != "Tool call failed" {
		t.Fatalf("unexpected unknown MCP tool outcome: %v", err)
	}

	mutex.Lock()
	events := append([]telemetry.Observation(nil), seen...)
	mutex.Unlock()
	if len(events) != 11 {
		t.Fatalf("want 11 observations, got %d: %+v", len(events), events)
	}
	want := []telemetry.Outcome{telemetry.Succeeded, telemetry.Rejected, telemetry.Failed, telemetry.Failed, telemetry.Rejected}
	unknown := events[10]
	if unknown.OperationID != "operation:shipping/unknown" || unknown.Code != "groot.invalid_request" || unknown.Outcome != telemetry.Rejected {
		t.Fatalf("unbounded unknown MCP completion: %+v", unknown)
	}
	for index, event := range events[:10] {
		transport := "http"
		if index >= 5 {
			transport = "mcp"
		}
		if event.OperationID != operation || event.Transport != transport || event.Outcome != want[index%5] || event.Duration <= 0 {
			t.Errorf("invalid completion %+v", event)
		}
	}
	spans := exporter.GetSpans()
	if len(spans) != 11 {
		t.Fatalf("want one span per operation, got %d", len(spans))
	}
	for index, span := range spans {
		failed := index < 10 && want[index%5] == telemetry.Failed
		if failed != (span.Status.Code == codes.Error) || failed != (len(span.Events) == 1) || strings.Contains(fmt.Sprintf("%+v", span), private) {
			t.Errorf("invalid bounded operation span %+v", span)
		}
	}
	var resource metricdata.ResourceMetrics
	if err := manual.Collect(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	total := uint64(0)
	for _, group := range resource.ScopeMetrics {
		for _, metric := range group.Metrics {
			if metric.Name != telemetry.DurationMetric || metric.Unit != "s" {
				t.Fatalf("invalid duration metric %+v", metric)
			}
			for _, point := range metric.Data.(metricdata.Histogram[float64]).DataPoints {
				total += point.Count
				if point.Sum <= 0 || strings.Contains(fmt.Sprintf("%+v", point.Attributes), private) {
					t.Errorf("invalid observations: %+v", point)
				}
			}
		}
	}
	if total != 11 {
		t.Errorf("duration histogram recorded %d operations", total)
	}
}

func metaCode(code string) string {
	if code == "" {
		return "<nil>"
	}
	return code
}
