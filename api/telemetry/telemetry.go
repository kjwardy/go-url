package telemetry

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/labstack/echo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const instrumentationName = "github.com/kjwardy/go-url/api"

type Config struct {
	Exporter           string
	ServiceVersion     string
	ServiceEnvironment string
}

func Init(ctx context.Context, config Config) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.TraceContext{})

	exporterName := strings.ToLower(strings.TrimSpace(config.Exporter))
	if exporterName == "" {
		exporterName = "none"
	}
	if exporterName == "none" {
		return func(context.Context) error { return nil }, nil
	}
	if exporterName != "otlp" {
		return nil, fmt.Errorf("unsupported OTEL_TRACES_EXPORTER %q; supported values are none and otlp", config.Exporter)
	}

	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("initialize OTLP trace exporter: %w", err)
	}

	serviceName := strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME"))
	if serviceName == "" {
		serviceName = "go-url-api"
	}
	attributes := []attribute.KeyValue{attribute.String("service.name", serviceName)}
	if config.ServiceVersion != "" {
		attributes = append(attributes, attribute.String("service.version", config.ServiceVersion))
	}
	if config.ServiceEnvironment != "" {
		attributes = append(attributes, attribute.String("deployment.environment.name", config.ServiceEnvironment))
	}
	serviceResource, err := resource.New(ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithAttributes(attributes...),
	)
	if err != nil {
		return nil, fmt.Errorf("create telemetry resource: %w", err)
	}

	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(serviceResource),
	)
	otel.SetTracerProvider(provider)
	return provider.Shutdown, nil
}

func Middleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			request := c.Request()
			ctx := otel.GetTextMapPropagator().Extract(request.Context(), propagation.HeaderCarrier(request.Header))
			c.SetRequest(request.WithContext(ctx))

			if skipTrace(request.URL.Path) {
				return next(c)
			}

			ctx, span := otel.Tracer(instrumentationName).Start(
				ctx,
				request.Method,
				trace.WithSpanKind(trace.SpanKindServer),
				trace.WithAttributes(attribute.String("http.request.method", request.Method)),
			)
			c.SetRequest(request.WithContext(ctx))

			err := next(c)
			status := c.Response().Status
			if status == 0 {
				status = 200
			}
			span.SetAttributes(attribute.Int("http.response.status_code", status))
			if route := c.Path(); route != "" {
				span.SetName(request.Method + " " + route)
				span.SetAttributes(attribute.String("http.route", route))
			}
			if requestID := c.Response().Header().Get(echo.HeaderXRequestID); requestID != "" {
				span.SetAttributes(attribute.String("http.request.id", requestID))
			}
			if status >= 500 {
				span.SetStatus(codes.Error, "HTTP server error")
				span.SetAttributes(attribute.String("error.type", "internal_server_error"))
			}
			span.End()
			return err
		}
	}
}

func DatabaseOperation[T any](ctx context.Context, name, operation string, run func(context.Context) (T, error)) (result T, err error) {
	ctx, span := otel.Tracer(instrumentationName).Start(
		ctx,
		name,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("db.system.name", "postgresql"),
			attribute.String("db.operation.name", operation),
		),
	)
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, "database operation failed")
		}
		span.End()
	}()
	return run(ctx)
}

func skipTrace(path string) bool {
	return path == "/health" || path == "/go" || strings.HasPrefix(path, "/go/")
}
