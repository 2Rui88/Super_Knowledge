package langfuse

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"superknowledge/internal/model"
	"superknowledge/internal/run"
)

type runAttributesKey struct{}

func (t *Tracer) StartRun(ctx context.Context, r run.Run) (context.Context, trace.Span) {
	if t == nil {
		return ctx, trace.SpanFromContext(context.Background())
	}
	session, _ := json.Marshal([]string{r.Key.Tenant, r.Key.Actor, r.Key.Agent, r.Key.Session})
	mac := hmac.New(sha256.New, t.sessionKey)
	mac.Write(session)
	attributes := []attribute.KeyValue{
		attribute.String("langfuse.trace.name", "knowledge_chat"),
		attribute.String("langfuse.session.id", hex.EncodeToString(mac.Sum(nil))),
		attribute.String("langfuse.observation.metadata.run_id", r.ID),
	}
	ctx = context.WithValue(ctx, runAttributesKey{}, attributes)
	ctx, span := t.tracer.Start(ctx, "knowledge_chat", trace.WithNewRoot(), trace.WithAttributes(attributes...))
	span.SetAttributes(attribute.String("langfuse.observation.type", "agent"))
	if !r.Created.IsZero() {
		span.SetAttributes(attribute.Int64("queue_ms", max(0, time.Since(r.Created).Milliseconds())))
	}
	return ctx, span
}

func FinishRun(span trace.Span, outcome run.Outcome, err error) {
	defer span.End()
	if !span.IsRecording() {
		return
	}
	status := outcome.Status
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, run.ErrTerminal):
		status = "stopped"
	case err != nil:
		status = "failed"
		span.SetStatus(codes.Error, errorCategory(err))
	case status == "":
		status = "failed"
		span.SetStatus(codes.Error, "incomplete_execution")
	}
	span.SetAttributes(attribute.String("run_status", status), attribute.String("run_reason", outcome.Reason))
}

func StartGeneration(ctx context.Context, name, purpose string, round, attempt int) (context.Context, trace.Span) {
	ctx, span := startChild(ctx, "model."+purpose, "generation")
	span.SetAttributes(
		attribute.String("langfuse.observation.model.name", name),
		attribute.String("purpose", purpose),
		attribute.Int("round", round),
		attribute.Int("attempt", attempt),
	)
	return ctx, span
}

func FinishGeneration(span trace.Span, reply model.Response, usage model.Usage, err error) {
	defer span.End()
	if !span.IsRecording() {
		return
	}
	if reply.InputUsageReported {
		span.SetAttributes(attribute.Int("gen_ai.usage.input_tokens", reply.Usage.Input))
	} else {
		span.SetAttributes(attribute.Int("langfuse.observation.metadata.estimated_input_tokens", usage.Input))
	}
	if reply.OutputUsageReported {
		span.SetAttributes(attribute.Int("gen_ai.usage.output_tokens", reply.Usage.Output))
	} else {
		span.SetAttributes(attribute.Int("langfuse.observation.metadata.estimated_output_tokens", usage.Output))
	}
	if err != nil {
		span.SetStatus(codes.Error, errorCategory(err))
	}
}

func StartTool(ctx context.Context, name string, round int) (context.Context, trace.Span) {
	switch name {
	case "search_knowledge", "read_document":
	default:
		name = "unknown_tool"
	}
	ctx, span := startChild(ctx, name, "tool")
	span.SetAttributes(attribute.Int("round", round))
	return ctx, span
}

func FinishTool(span trace.Span, status string, matches int) {
	span.SetAttributes(attribute.String("tool_status", status), attribute.Int("matches", matches))
	if status != "ok" && status != "no_match" {
		span.SetStatus(codes.Error, status)
	}
	span.End()
}

func startChild(ctx context.Context, name, kind string) (context.Context, trace.Span) {
	attributes, ok := ctx.Value(runAttributesKey{}).([]attribute.KeyValue)
	if !ok {
		return ctx, trace.SpanFromContext(context.Background())
	}
	parent := trace.SpanFromContext(ctx)
	ctx, span := parent.TracerProvider().Tracer(scope).Start(ctx, name, trace.WithAttributes(attributes...))
	span.SetAttributes(attribute.String("langfuse.observation.type", kind))
	return ctx, span
}

func errorCategory(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, model.ErrContext):
		return "context_limit"
	case errors.Is(err, model.ErrTemporary):
		return "temporary_model_error"
	case errors.Is(err, run.ErrTerminal):
		return "run_terminal"
	default:
		return "failed"
	}
}
