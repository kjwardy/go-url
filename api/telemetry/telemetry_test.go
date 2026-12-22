package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kjwardy/go-url/api/logging"
	"github.com/labstack/echo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestMiddlewareCorrelatesLogsAndDatabaseSpans(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	previousProvider := otel.GetTracerProvider()
	previousPropagator := otel.GetTextMapPropagator()
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown tracer provider: %v", err)
		}
		otel.SetTracerProvider(previousProvider)
		otel.SetTextMapPropagator(previousPropagator)
	})

	var logOutput bytes.Buffer
	logger := logging.New(logging.Config{JSON: true, Output: &logOutput})
	e := echo.New()
	e.Use(Middleware(), logger.Middleware())
	e.GET("/api/url/:key", func(c echo.Context) error {
		_, err := DatabaseOperation(c.Request().Context(), "postgresql SELECT urls", "SELECT", func(context.Context) (struct{}, error) {
			return struct{}{}, nil
		})
		if err != nil {
			return err
		}
		return c.NoContent(http.StatusOK)
	})

	request := httptest.NewRequest(http.MethodGet, "/api/url/handbook", nil)
	request.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	response := httptest.NewRecorder()
	e.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}

	var logEntry map[string]interface{}
	if err := json.Unmarshal(bytes.TrimSpace(logOutput.Bytes()), &logEntry); err != nil {
		t.Fatalf("decode request log: %v", err)
	}
	if logEntry["trace.id"] != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("trace.id = %v, want the propagated trace ID", logEntry["trace.id"])
	}
	serverSpanID, ok := logEntry["span.id"].(string)
	if !ok || serverSpanID == "" || serverSpanID == "00f067aa0ba902b7" {
		t.Fatalf("span.id = %v, want the server span ID", logEntry["span.id"])
	}

	spans := exporter.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("exported %d spans, want server and database spans", len(spans))
	}
	var serverSpan, databaseSpan *tracetest.SpanStub
	for i := range spans {
		switch spans[i].Name {
		case "GET /api/url/:key":
			serverSpan = &spans[i]
		case "postgresql SELECT urls":
			databaseSpan = &spans[i]
		}
	}
	if serverSpan == nil || databaseSpan == nil {
		t.Fatalf("missing expected spans: %#v", spans)
	}
	if got := serverSpan.SpanContext.TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("server trace ID = %s, want propagated trace ID", got)
	}
	if got := serverSpan.SpanContext.SpanID().String(); got != serverSpanID {
		t.Errorf("server span ID = %s, want logged span ID %s", got, serverSpanID)
	}
	if got := databaseSpan.Parent.SpanID(); got != serverSpan.SpanContext.SpanID() {
		t.Errorf("database span parent = %s, want server span %s", got, serverSpan.SpanContext.SpanID())
	}
	databaseAttributes := make(map[string]string, len(databaseSpan.Attributes))
	for _, attribute := range databaseSpan.Attributes {
		databaseAttributes[string(attribute.Key)] = attribute.Value.AsString()
	}
	if databaseAttributes["db.system.name"] != "postgresql" || databaseAttributes["db.operation.name"] != "SELECT" {
		t.Errorf("database span attributes = %#v", databaseAttributes)
	}
	if len(databaseAttributes) != 2 {
		t.Errorf("database span includes unexpected attributes: %#v", databaseAttributes)
	}
}
