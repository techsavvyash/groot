package telemetry

import (
	"slices"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestOperationSpanBoundary(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	recorder, err := New(Options{TracerProvider: provider})
	if err != nil {
		t.Fatal(err)
	}
	_, finish := recorder.Start(t.Context(), "http", "operation:shipping/quote")
	finish(Failed, "groot.internal")
	spans := exporter.GetSpans()
	if len(spans) != 1 || spans[0].Name != OperationSpan {
		t.Fatalf("unexpected spans: %+v", spans)
	}
	var keys []string
	for _, item := range spans[0].Attributes {
		keys = append(keys, string(item.Key))
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"error.code", "error.type", "operation.id", "outcome", "transport"}) {
		t.Fatalf("unexpected bounded attributes: %v", keys)
	}
}
