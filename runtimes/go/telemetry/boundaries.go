package telemetry

import (
	"context"
	"regexp"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	WorkflowStepSpan = "groot.workflow.step"
	StorageSpan      = "groot.storage"
)

var boundaryID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)

func validBoundaryID(id, prefix string) bool {
	part, ok := strings.CutPrefix(id, prefix)
	return ok && len(id) <= 160 && boundaryID.MatchString(part)
}

func ignoreBoundary(error) {}

// StartStep observes an explicitly declared workflow step beneath the active span.
// Pass the returned context into the step and finish it with the operation error.
func StartStep(ctx context.Context, workflowID, stepID string) (context.Context, func(error)) {
	if !validBoundaryID(workflowID, "workflow:") || !validBoundaryID(stepID, "step:") {
		return ctx, ignoreBoundary
	}
	return startBoundary(ctx, WorkflowStepSpan,
		attribute.String("workflow.id", workflowID), attribute.String("step.id", stepID))
}

// StartStorage observes a read or write against an explicitly declared store.
func StartStorage(ctx context.Context, storageID, action string) (context.Context, func(error)) {
	if !validBoundaryID(storageID, "storage:") || (action != "read" && action != "write") {
		return ctx, ignoreBoundary
	}
	return startBoundary(ctx, StorageSpan,
		attribute.String("storage.id", storageID), attribute.String("storage.action", action))
}

func startBoundary(ctx context.Context, name string, attributes ...attribute.KeyValue) (child context.Context, finish func(error)) {
	child, finish = ctx, ignoreBoundary
	if ctx == nil {
		return
	}
	defer func() {
		if recover() != nil {
			child, finish = ctx, ignoreBoundary
		}
	}()
	parent := trace.SpanFromContext(ctx)
	if !parent.SpanContext().IsValid() {
		return
	}
	child, span := parent.TracerProvider().Tracer(scope).Start(ctx, name, trace.WithAttributes(attributes...))
	var once sync.Once
	finish = func(err error) {
		once.Do(func() {
			defer func() { _ = recover() }()
			defer span.End()
			outcome := Succeeded
			if err != nil {
				outcome = Failed
				span.SetStatus(codes.Error, "Boundary failed")
			}
			span.SetAttributes(attribute.String("outcome", string(outcome)))
		})
	}
	return
}
