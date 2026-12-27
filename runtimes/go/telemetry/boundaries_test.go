package telemetry

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestNestedBoundariesUseInjectedProvider(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	defer provider.Shutdown(t.Context())
	var observations []Observation
	recorder, err := New(Options{TracerProvider: provider, Sink: func(entry Observation) {
		observations = append(observations, entry)
	}})
	if err != nil {
		t.Fatal(err)
	}
	const private = "SELECT private_customer FROM journal"
	ctx, end := recorder.Start(t.Context(), "http", "operation:billing/pay")
	step, endStep := StartStep(ctx, "workflow:billing/pay", "step:persist")
	storage, endStorage := StartStorage(step, "storage:billing/journal", "write")
	for _, probe := range []func() (any, func(error)){
		func() (any, func(error)) { return StartStorage(storage, "storage:billing/journal", private) },
		func() (any, func(error)) { return StartStorage(storage, strings.Repeat("x", 161), "read") },
		func() (any, func(error)) { return StartStep(storage, "operation:billing/pay", "step:persist") },
		func() (any, func(error)) { return StartStep(storage, "workflow:billing/pay", "step:"+private) },
	} {
		unchanged, finish := probe()
		if unchanged != storage {
			t.Fatal("invalid boundary changed context")
		}
		finish(errors.New(private))
	}
	endStorage(errors.New(private))
	endStorage(nil)
	endStep(nil)
	endStep(errors.New(private))
	end(Succeeded, "")
	spans := exporter.GetSpans()
	if len(spans) != 3 || len(observations) != 1 || observations[0].OperationID != "operation:billing/pay" {
		t.Fatalf("expected three spans and one operation observation: %v %+v", len(spans), observations)
	}
	write, workflow, operation := spans[0], spans[1], spans[2]
	if write.Name != StorageSpan || workflow.Name != WorkflowStepSpan || operation.Name != OperationSpan ||
		write.Parent.SpanID() != workflow.SpanContext.SpanID() || workflow.Parent.SpanID() != operation.SpanContext.SpanID() ||
		write.SpanContext.TraceID() != operation.SpanContext.TraceID() || workflow.SpanContext.TraceID() != operation.SpanContext.TraceID() {
		t.Fatal("unexpected exported span lineage")
	}
	for _, tc := range []struct {
		span   tracetest.SpanStub
		want   map[string]string
		status codes.Code
	}{
		{write, map[string]string{"storage.id": "storage:billing/journal", "storage.action": "write", "outcome": "failed"}, codes.Error},
		{workflow, map[string]string{"workflow.id": "workflow:billing/pay", "step.id": "step:persist", "outcome": "success"}, codes.Unset},
	} {
		attrs := make(map[string]string)
		for _, item := range tc.span.Attributes {
			attrs[string(item.Key)] = item.Value.AsString()
		}
		if !reflect.DeepEqual(attrs, tc.want) || tc.span.Status.Code != tc.status ||
			len(tc.span.Events) != 0 || strings.Contains(fmt.Sprint(tc.span), private) {
			t.Fatalf("unexpected bounded %s span: %+v", tc.span.Name, tc.span)
		}
	}
}
