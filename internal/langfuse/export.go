package langfuse

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const scope = "superknowledge/chat"

// Open starts an exporter for the chat worker when explicitly enabled.
func Open(ctx context.Context, log *slog.Logger) *Tracer {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("SK_LANGFUSE_ENABLED")), "true") {
		return nil
	}
	host := strings.TrimSpace(os.Getenv("SK_LANGFUSE_HOST"))
	publicKey := strings.TrimSpace(os.Getenv("SK_LANGFUSE_PUBLIC_KEY"))
	secretKey := strings.TrimSpace(os.Getenv("SK_LANGFUSE_SECRET_KEY"))
	endpoint, err := tracesEndpoint(host)
	if err != nil || publicKey == "" || secretKey == "" {
		log.Warn("Langfuse disabled: configure an HTTPS host and both project keys")
		return nil
	}
	exporter, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpointURL(endpoint),
		otlptracehttp.WithHTTPClient(&http.Client{
			Timeout:       3 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}),
		otlptracehttp.WithHeaders(map[string]string{
			"Authorization":                "Basic " + base64.StdEncoding.EncodeToString([]byte(publicKey+":"+secretKey)),
			"x-langfuse-ingestion-version": "4",
		}),
	)
	if err != nil {
		log.Warn("Langfuse disabled: could not initialize the trace exporter")
		return nil
	}
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", "super-knowledge"))),
		sdktrace.WithBatcher(exporter, sdktrace.WithExportTimeout(4*time.Second)),
	)
	return &Tracer{provider: provider, tracer: provider.Tracer(scope), sessionKey: []byte(secretKey), log: log}
}

type Tracer struct {
	provider   *sdktrace.TracerProvider
	tracer     trace.Tracer
	sessionKey []byte
	log        *slog.Logger
}

func (t *Tracer) Close() {
	if t == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := t.provider.Shutdown(ctx); err != nil {
		t.log.Warn("Could not flush all Langfuse spans before shutdown")
	}
}

func tracesEndpoint(host string) (string, error) {
	u, err := url.Parse(host)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.TrimRight(u.Path, "/") != "" {
		return "", errors.New("Langfuse host must be an HTTPS origin")
	}
	u.Path = "/api/public/otel/v1/traces"
	return u.String(), nil
}
