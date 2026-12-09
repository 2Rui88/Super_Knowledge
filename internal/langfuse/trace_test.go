package langfuse

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"superknowledge/internal/model"
	"superknowledge/internal/run"
)

func TestChatSpansCarryOnlyTracingFields(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	tracer := &Tracer{tracer: provider.Tracer(scope), sessionKey: []byte("fixture-key")}
	ctx, root := tracer.StartRun(context.Background(), run.Run{
		ID: "run-1", Question: "private question", Key: run.Key{Session: "private session"},
	})

	_, first := StartGeneration(ctx, "fixture-model", "agent", 1, 1)
	FinishGeneration(first, model.Response{}, model.Usage{Input: 12},
		fmt.Errorf("%w: private upstream error", model.ErrTemporary))
	_, retry := StartGeneration(ctx, "fixture-model", "agent", 1, 2)
	reply := model.Response{Usage: model.Usage{Input: 12}, InputUsageReported: true, OutputUsageReported: true}
	FinishGeneration(retry, reply, model.Usage{Input: 12, Output: 4}, nil)
	_, tool := StartTool(ctx, "private unexpected tool name", 1)
	FinishTool(tool, "invalid_arguments", 0)
	FinishRun(root, run.Outcome{Status: "completed", Answer: "private answer"}, nil)

	spans := recorder.Ended()
	if len(spans) != 4 {
		t.Fatalf("exported %d spans, want 4", len(spans))
	}
	rootSpan := spans[3]
	session := spanAttribute(rootSpan, "langfuse.session.id").AsString()
	if session == "" || rootSpan.Parent().IsValid() {
		t.Fatal("expected a root span with a session identifier")
	}
	for i, span := range spans {
		if i < 3 && span.Parent().SpanID() != rootSpan.SpanContext().SpanID() {
			t.Fatalf("span %q is missing the run parent", span.Name())
		}
		if spanAttribute(span, "langfuse.observation.metadata.run_id").AsString() != "run-1" ||
			spanAttribute(span, "langfuse.session.id").AsString() != session {
			t.Fatalf("span %q is missing the run context", span.Name())
		}
		if strings.Contains(fmt.Sprint(span.Name(), span.Attributes(), span.Status()), "private") {
			t.Fatalf("span %q contains raw input", span.Name())
		}
	}
	if spans[0].Status().Code != codes.Error ||
		spanAttribute(spans[0], "langfuse.observation.metadata.estimated_input_tokens").AsInt64() != 12 {
		t.Fatal("expected a failed generation with estimated token usage")
	}
	output := spanAttribute(spans[1], "gen_ai.usage.output_tokens")
	if spanAttribute(spans[1], "attempt").AsInt64() != 2 || output.Type() != attribute.INT64 || output.AsInt64() != 0 {
		t.Fatal("expected the second attempt with the reported zero output tokens")
	}
}

func spanAttribute(span sdktrace.ReadOnlySpan, key attribute.Key) attribute.Value {
	for _, attr := range span.Attributes() {
		if attr.Key == key {
			return attr.Value
		}
	}
	return attribute.Value{}
}
