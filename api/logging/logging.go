package logging

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/labstack/echo"
	"go.opentelemetry.io/otel/trace"
)

const (
	ecsVersion          = "9.5.0" // ECS schema version emitted in all events
	requestIDContextKey = "request_id"
	queryLogsContextKey = "query_logs"
)

var (
	requestIDPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`) // Valid request ID characters and length
	requestIDFallback uint64                                          // Counter for request ID generation when crypto rand fails
)

type Config struct {
	JSON               bool
	Output             io.Writer
	ServiceVersion     string
	ServiceEnvironment string
}

type Logger struct {
	json               bool
	output             io.Writer
	serviceVersion     string
	serviceEnvironment string
	mu                 sync.Mutex
}

type queryLog struct {
	key        string
	successful bool
	sourceIP   string
	username   string
}

type AuditAction string
type AuditOutcome string

const (
	AuditAuthenticationLogin   AuditAction = "audit.authentication.login"
	AuditAuthenticationLogout  AuditAction = "audit.authentication.logout"
	AuditAuthenticationFailure AuditAction = "audit.authentication.failure"
	AuditURLCreate             AuditAction = "audit.url.create"
	AuditURLUpdate             AuditAction = "audit.url.update"
	AuditURLDelete             AuditAction = "audit.url.delete"

	AuditSuccess AuditOutcome = "success"
	AuditFailure AuditOutcome = "failure"
)

type AuditEvent struct {
	Action    AuditAction
	Outcome   AuditOutcome
	RequestID string
	TraceID   string
	SpanID    string
	SourceIP  string
	Provider  string
	Username  string
	Subject   string
	ErrorType string
	URLKey    string
}

func New(config Config) *Logger {
	if config.Output == nil {
		config.Output = os.Stdout
	}
	return &Logger{
		json:               config.JSON,
		output:             config.Output,
		serviceVersion:     config.ServiceVersion,
		serviceEnvironment: config.ServiceEnvironment,
	}
}

func (l *Logger) Middleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			// Validate or replace incoming request ID
			requestID := c.Request().Header.Get(echo.HeaderXRequestID)
			if !validRequestID(requestID) {
				requestID = newRequestID()
			}
			c.Set(requestIDContextKey, requestID)
			c.Response().Header().Set(echo.HeaderXRequestID, requestID)

			// Measure request duration and log on completion
			start := time.Now()
			err := next(c)
			if err != nil {
				c.Error(err)
			}
			duration := time.Since(start)
			traceID, spanID := TraceIDs(c.Request().Context())
			l.queryLogs(c, requestID, duration, traceID, spanID)
			if !skipRequest(c.Request().URL.Path) {
				l.request(c, requestID, duration, err, traceID, spanID)
			}
			return nil
		}
	}
}

func RequestID(c echo.Context) string {
	requestID, _ := c.Get(requestIDContextKey).(string)
	return requestID
}

func TraceIDs(ctx context.Context) (string, string) {
	spanContext := trace.SpanContextFromContext(ctx)
	if !spanContext.IsValid() {
		return "", ""
	}
	return spanContext.TraceID().String(), spanContext.SpanID().String()
}

func (l *Logger) AuthenticationFailure(ctx context.Context, requestID, provider, errorType, sourceIP string) {
	traceID, spanID := TraceIDs(ctx)
	l.Audit(AuditEvent{
		Action:    AuditAuthenticationFailure,
		Outcome:   AuditFailure,
		RequestID: requestID,
		TraceID:   traceID,
		SpanID:    spanID,
		SourceIP:  sourceIP,
		Provider:  provider,
		ErrorType: errorType,
	})
}

func (l *Logger) Audit(event AuditEvent) {
	message, category, eventTypes := auditDescriptor(event.Action)
	if event.Outcome == AuditFailure {
		switch event.Action {
		case AuditURLCreate:
			message = "URL creation failed"
		case AuditURLUpdate:
			message = "URL update failed"
		case AuditURLDelete:
			message = "URL deletion failed"
		}
	}
	level := "INFO"
	if event.Outcome == AuditFailure {
		level = "WARN"
	}
	fields := l.base(level, message, string(event.Action), time.Now().UTC())
	fields["event.kind"] = "event"
	fields["event.dataset"] = "go_url.audit"
	fields["event.category"] = category
	fields["event.type"] = eventTypes
	fields["event.outcome"] = string(event.Outcome)
	if event.RequestID != "" {
		fields["http.request.id"] = event.RequestID
	}
	if event.TraceID != "" {
		fields["trace.id"] = event.TraceID
	}
	if event.SpanID != "" {
		fields["span.id"] = event.SpanID
	}
	if event.SourceIP != "" {
		fields["source.ip"] = event.SourceIP
	}
	if event.Provider != "" {
		fields["auth.provider"] = event.Provider
	}
	if event.Username != "" {
		fields["user.name"] = event.Username
	}
	if event.Subject != "" {
		fields["user.id"] = event.Subject
	}
	if event.ErrorType != "" {
		fields["error.type"] = event.ErrorType
	}
	if event.URLKey != "" {
		fields["go_url.url.key"] = event.URLKey
	}
	l.writeJSON(fields)
}

func auditDescriptor(action AuditAction) (string, []string, []string) {
	switch action {
	case AuditAuthenticationLogin:
		return "User login succeeded", []string{"authentication"}, []string{"user", "start"}
	case AuditAuthenticationLogout:
		return "User logout succeeded", []string{"authentication"}, []string{"user", "end"}
	case AuditAuthenticationFailure:
		return "Authentication failed", []string{"authentication"}, []string{"user", "error"}
	case AuditURLCreate:
		return "URL created", []string{"web"}, []string{"creation"}
	case AuditURLUpdate:
		return "URL updated", []string{"web"}, []string{"change"}
	case AuditURLDelete:
		return "URL deleted", []string{"web"}, []string{"deletion"}
	default:
		return "Audit event", []string{"web"}, []string{"info"}
	}
}

func (l *Logger) Event(level, message, action, result string, attributes map[string]interface{}) {
	l.event(context.Background(), level, message, action, result, attributes)
}

func (l *Logger) EventWithContext(ctx context.Context, level, message, action, result string, attributes map[string]interface{}) {
	l.event(ctx, level, message, action, result, attributes)
}

func (l *Logger) event(ctx context.Context, level, message, action, result string, attributes map[string]interface{}) {
	fields := l.base(level, message, action, time.Now().UTC())
	fields["event.outcome"] = result
	if traceID, spanID := TraceIDs(ctx); traceID != "" {
		fields["trace.id"] = traceID
		fields["span.id"] = spanID
	}
	for key, value := range attributes {
		switch key {
		case "@timestamp", "ecs.version", "log.level", "message", "event.action", "event.kind", "event.dataset", "event.outcome", "service.name", "service.version", "service.environment", "trace.id", "span.id":
			continue
		default:
			fields[key] = value
		}
	}
	l.write(fields)
}

func (l *Logger) QueueQuery(c echo.Context, key string, successful bool, sourceIP, username string) {
	events, _ := c.Get(queryLogsContextKey).([]queryLog)
	events = append(events, queryLog{
		key:        key,
		successful: successful,
		sourceIP:   sourceIP,
		username:   username,
	})
	c.Set(queryLogsContextKey, events)
}

func (l *Logger) queryLogs(c echo.Context, requestID string, duration time.Duration, traceID, spanID string) {
	events, _ := c.Get(queryLogsContextKey).([]queryLog)
	for _, event := range events {
		l.query(c.Response().Status, requestID, event, duration, traceID, spanID)
	}
}

func (l *Logger) query(status int, requestID string, event queryLog, duration time.Duration, traceID, spanID string) {
	// Set message and outcome based on resolution result
	message := "URL query unresolved"
	if event.successful {
		message = "URL query resolved"
	}
	fields := l.base("INFO", message, "go_url.query", time.Now().UTC())
	fields["event.category"] = []string{"web"}
	fields["event.type"] = []string{"access"}
	fields["event.outcome"] = outcome(event.successful)
	fields["http.request.id"] = requestID
	if traceID != "" {
		fields["trace.id"] = traceID
		fields["span.id"] = spanID
	}
	fields["http.response.status_code"] = status
	fields["event.duration"] = duration.Nanoseconds()
	fields["go_url.query.key"] = event.key
	fields["go_url.query.successful"] = event.successful
	if event.sourceIP != "" {
		fields["source.ip"] = event.sourceIP
	}
	if event.username != "" {
		fields["user.name"] = event.username
	}
	l.write(fields)
}

func (l *Logger) request(c echo.Context, requestID string, duration time.Duration, err error, traceID, spanID string) {
	// Determine log level and outcome from HTTP status
	status := c.Response().Status
	level := "INFO"
	if status >= http.StatusInternalServerError {
		level = "ERROR"
	} else if status >= http.StatusBadRequest {
		level = "WARN"
	}
	fields := l.base(level, "HTTP request completed", "http.server.request", time.Now().UTC())
	fields["event.category"] = []string{"web"}
	fields["event.type"] = []string{"access"}
	fields["event.outcome"] = outcome(status < http.StatusBadRequest)
	fields["event.duration"] = duration.Nanoseconds()
	fields["http.request.id"] = requestID
	if traceID != "" {
		fields["trace.id"] = traceID
		fields["span.id"] = spanID
	}
	fields["http.request.method"] = c.Request().Method
	fields["http.route"] = route(c)
	fields["http.response.status_code"] = status
	// Add sanitized error details for failures
	if err != nil || status >= http.StatusInternalServerError {
		errorType, message := safeError(err, status)
		fields["error.type"] = errorType
		fields["error.message"] = message
	}
	l.write(fields)
}

func (l *Logger) base(level, message, action string, timestamp time.Time) map[string]interface{} {
	// Build common ECS fields present in all events
	fields := map[string]interface{}{
		"@timestamp":   timestamp.Format(time.RFC3339Nano),
		"ecs.version":  ecsVersion,
		"log.level":    level,
		"message":      message,
		"event.action": action,
		"service.name": "go-url-api",
	}
	// Add optional service metadata
	if l.serviceVersion != "" {
		fields["service.version"] = l.serviceVersion
	}
	if l.serviceEnvironment != "" {
		fields["service.environment"] = l.serviceEnvironment
	}
	return fields
}

func (l *Logger) write(fields map[string]interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Emit JSON when configured, otherwise use human-readable format
	if l.json {
		l.writeJSONLocked(fields)
		return
	}
	_, _ = fmt.Fprintf(l.output, "%s %s %s", fields["@timestamp"], fields["log.level"], fields["message"])
	// Append relevant fields in key=value format
	for _, key := range []string{"event.action", "event.category", "event.type", "event.outcome", "auth.provider", "http.request.id", "trace.id", "span.id", "http.request.method", "http.route", "http.response.status_code", "event.duration", "source.ip", "user.name", "go_url.query.key", "go_url.query.successful", "database.system", "database.operation", "slack.operation", "background.task", "application.component", "server.port", "error.type", "error.message"} {
		if value, ok := fields[key]; ok {
			_, _ = fmt.Fprintf(l.output, " %s=%v", humanKey(key), value)
		}
	}
	_, _ = fmt.Fprintln(l.output)
}

func (l *Logger) writeJSON(fields map[string]interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.writeJSONLocked(fields)
}

func (l *Logger) writeJSONLocked(fields map[string]interface{}) {
	_ = json.NewEncoder(l.output).Encode(fields)
}

func humanKey(key string) string {
	switch key {
	case "http.request.id":
		return "request_id"
	case "trace.id":
		return "trace_id"
	case "span.id":
		return "span_id"
	case "http.request.method":
		return "method"
	case "http.response.status_code":
		return "status"
	case "event.duration":
		return "duration_ns"
	case "go_url.query.key":
		return "key"
	case "go_url.query.successful":
		return "successful"
	case "database.operation":
		return "database_operation"
	case "database.system":
		return "database_system"
	case "slack.operation":
		return "slack_operation"
	case "background.task":
		return "task"
	case "application.component":
		return "component"
	case "server.port":
		return "port"
	case "event.action":
		return "event"
	case "event.outcome":
		return "outcome"
	case "http.route":
		return "route"
	case "source.ip":
		return "source_ip"
	case "user.name":
		return "user"
	case "error.type":
		return "error_type"
	case "error.message":
		return "error_message"
	default:
		return key
	}
}

func outcome(successful bool) string {
	if successful {
		return "success"
	}
	return "failure"
}

func validRequestID(requestID string) bool {
	return requestIDPattern.MatchString(requestID)
}

func newRequestID() string {
	// Prefer cryptographically random bytes; fall back to a deterministic hash if unavailable
	value := make([]byte, 16)
	if _, err := rand.Read(value); err == nil {
		return hex.EncodeToString(value)
	}
	fallback := fmt.Sprintf("%d-%d", time.Now().UnixNano(), atomic.AddUint64(&requestIDFallback, 1))
	hash := sha256.Sum256([]byte(fallback))
	return hex.EncodeToString(hash[:16])
}

func skipRequest(path string) bool {
	return path == "/health" || path == "/go" || strings.HasPrefix(path, "/go/")
}

func route(c echo.Context) string {
	if path := c.Path(); path != "" {
		return path
	}
	return "unmatched"
}

func safeError(err error, status int) (string, string) {
	// Return a generic message for 5xx errors; use public error message for 4xx responses
	if status >= http.StatusInternalServerError {
		return "internal_server_error", "Internal server error"
	}
	if httpError, ok := err.(*echo.HTTPError); ok {
		if message, ok := httpError.Message.(string); ok {
			return "http_error", message
		}
	}
	return "http_error", http.StatusText(status)
}
