// Package telemetry records bounded application-operation metrics and spans.
package telemetry

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const (
	DurationMetric = "groot.operation.duration"
	OperationSpan  = "groot.operation"
	scope          = "github.com/techsavvyash/groot/runtimes/go"
)

type Outcome string

const (
	Succeeded Outcome = "success"
	Rejected  Outcome = "rejected"
	Failed    Outcome = "failed"
)

// Observation contains only the bounded fields exported for an operation.
type Observation struct {
	Transport   string
	OperationID string
	Outcome     Outcome
	Code        string
	Duration    time.Duration
}

// Options accepts native OpenTelemetry providers. Empty providers use the
// process defaults. Sink receives the same sanitized completion record.
type Options struct {
	MeterProvider  metric.MeterProvider
	TracerProvider trace.TracerProvider
	Sink           func(Observation)
}

type Recorder struct {
	options  Options
	duration metric.Float64Histogram
	tracer   trace.Tracer
}

func New(options Options) (*Recorder, error) {
	if options.MeterProvider == nil {
		options.MeterProvider = otel.GetMeterProvider()
	}
	if options.TracerProvider == nil {
		options.TracerProvider = otel.GetTracerProvider()
	}
	duration, err := options.MeterProvider.Meter(scope).Float64Histogram(DurationMetric,
		metric.WithDescription("Time for a completed inbound Groot operation"),
		metric.WithUnit("s"))
	if err != nil {
		return nil, errors.New("initialize operation duration histogram")
	}
	return &Recorder{options: options, duration: duration, tracer: options.TracerProvider.Tracer(scope)}, nil
}

// Start returns a context and an idempotent completion function.
func (r *Recorder) Start(ctx context.Context, transport, operation string) (context.Context, func(Outcome, string)) {
	started := time.Now()
	labels := []attribute.KeyValue{attribute.String("transport", transport), attribute.String("operation.id", operation)}
	ctx, span := r.tracer.Start(ctx, OperationSpan, trace.WithAttributes(labels...))
	var finished sync.Once
	return ctx, func(outcome Outcome, code string) {
		finished.Do(func() {
			duration := time.Since(started)
			labels = append(labels, attribute.String("outcome", string(outcome)))
			if code != "" {
				labels = append(labels, attribute.String("error.code", code))
			}
			if outcome == Failed {
				labels = append(labels, attribute.String("error.type", code))
				span.SetStatus(codes.Error, "Operation failed")
				span.RecordError(errors.New(code))
			}
			span.SetAttributes(labels...)
			r.duration.Record(ctx, duration.Seconds(), metric.WithAttributes(labels...))
			span.End()
			if r.options.Sink != nil {
				emit(r.options.Sink, Observation{Transport: transport, OperationID: operation, Outcome: outcome, Code: code, Duration: duration})
			}
		})
	}
}

func emit(sink func(Observation), event Observation) {
	defer func() { _ = recover() }()
	sink(event)
}

// Flush flushes configured providers when they expose a lifecycle hook.
// Providers remain owned by the application.
func (r *Recorder) Flush(ctx context.Context) error {
	type flusher interface{ ForceFlush(context.Context) error }
	var result error
	for _, provider := range []any{r.options.MeterProvider, r.options.TracerProvider} {
		if flush, ok := provider.(flusher); ok {
			if err := flush.ForceFlush(ctx); err != nil {
				result = errors.New("flush operation telemetry")
			}
		}
	}
	return result
}
