package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo"
)

func TestJSONRequestLog(t *testing.T) {
	var output bytes.Buffer
	logger := New(Config{JSON: true, Output: &output, ServiceVersion: "1.2.3", ServiceEnvironment: "test"})
	e := echo.New()
	e.Use(logger.Middleware())
	e.GET("/api/url/:key", func(c echo.Context) error {
		return c.NoContent(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/url/handbook?token=secret", nil)
	req.Header.Set(echo.HeaderXRequestID, "existing-request-id")
	req.Header.Set(echo.HeaderAuthorization, "Bearer secret")
	req.Header.Set(echo.HeaderCookie, "session=secret")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	entry := decodeEntry(t, output.Bytes())
	assertEqual(t, entry["log.level"], "INFO")
	assertEqual(t, entry["message"], "HTTP request completed")
	assertEqual(t, entry["event.action"], "http.server.request")
	assertStringArray(t, entry, "event.category", "web")
	assertStringArray(t, entry, "event.type", "access")
	assertEqual(t, entry["event.outcome"], "success")
	assertEqual(t, entry["ecs.version"], "9.5.0")
	assertEqual(t, entry["service.name"], "go-url-api")
	assertEqual(t, entry["service.version"], "1.2.3")
	assertEqual(t, entry["service.environment"], "test")
	assertEqual(t, entry["http.request.id"], "existing-request-id")
	assertEqual(t, entry["http.request.method"], http.MethodGet)
	assertEqual(t, entry["http.route"], "/api/url/:key")
	assertEqual(t, entry["http.response.status_code"], float64(http.StatusNoContent))
	if _, ok := entry["event.duration"].(float64); !ok {
		t.Fatalf("event.duration is not numeric: %#v", entry["event.duration"])
	}
	if _, ok := entry["@timestamp"].(string); !ok {
		t.Fatalf("@timestamp is not a string: %#v", entry["@timestamp"])
	}
	logged := output.String()
	for _, sensitive := range []string{"token", "secret", "Authorization", "Cookie", "handbook"} {
		if strings.Contains(logged, sensitive) {
			t.Errorf("log contains excluded value %q: %s", sensitive, logged)
		}
	}
}

func TestRequestIDValidation(t *testing.T) {
	tables := []struct {
		name     string
		incoming string
		retained bool
	}{
		{name: "valid", incoming: "request.ID_123-abc", retained: true},
		{name: "invalid characters", incoming: "request id", retained: false},
		{name: "too long", incoming: strings.Repeat("a", 129), retained: false},
		{name: "missing", retained: false},
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			var output bytes.Buffer
			logger := New(Config{JSON: true, Output: &output})
			e := echo.New()
			e.Use(logger.Middleware())
			e.GET("/api/test", func(c echo.Context) error {
				return c.NoContent(http.StatusOK)
			})
			req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
			if table.incoming != "" {
				req.Header.Set(echo.HeaderXRequestID, table.incoming)
			}
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			requestID := rec.Header().Get(echo.HeaderXRequestID)
			if !validRequestID(requestID) {
				t.Fatalf("response request ID is invalid: %q", requestID)
			}
			if table.retained && requestID != table.incoming {
				t.Errorf("request ID = %q, want %q", requestID, table.incoming)
			}
			if !table.retained && requestID == table.incoming {
				t.Errorf("invalid request ID was retained: %q", requestID)
			}
			entry := decodeEntry(t, output.Bytes())
			assertEqual(t, entry["http.request.id"], requestID)
		})
	}
}

func TestSkippedRequestsAreNotLogged(t *testing.T) {
	for _, path := range []string{"/health", "/go", "/go/config.js", "/go/assets/app.js"} {
		t.Run(path, func(t *testing.T) {
			var output bytes.Buffer
			logger := New(Config{JSON: true, Output: &output})
			e := echo.New()
			e.Use(logger.Middleware())
			e.GET("/*", func(c echo.Context) error {
				return c.NoContent(http.StatusOK)
			})
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if output.Len() != 0 {
				t.Errorf("unexpected log output: %s", output.String())
			}
			if rec.Header().Get(echo.HeaderXRequestID) == "" {
				t.Error("request ID header was not set")
			}
		})
	}
}

func TestQueryLog(t *testing.T) {
	var output bytes.Buffer
	logger := New(Config{JSON: true, Output: &output})
	e := echo.New()
	e.Use(logger.Middleware())
	e.GET("/query", func(c echo.Context) error {
		logger.QueueQuery(c, "handbook", false, "203.0.113.25", "alice")
		return c.NoContent(http.StatusNotFound)
	})
	req := httptest.NewRequest(http.MethodGet, "/query", nil)
	req.Header.Set(echo.HeaderXRequestID, "request-123")
	e.ServeHTTP(httptest.NewRecorder(), req)

	entry := decodeFirstEntry(t, output.Bytes())
	assertEqual(t, entry["log.level"], "INFO")
	assertEqual(t, entry["message"], "URL query unresolved")
	assertEqual(t, entry["event.action"], "go_url.query")
	assertStringArray(t, entry, "event.category", "web")
	assertStringArray(t, entry, "event.type", "access")
	assertEqual(t, entry["event.outcome"], "failure")
	assertEqual(t, entry["ecs.version"], "9.5.0")
	assertEqual(t, entry["http.request.id"], "request-123")
	assertEqual(t, entry["http.response.status_code"], float64(http.StatusNotFound))
	assertEqual(t, entry["source.ip"], "203.0.113.25")
	assertEqual(t, entry["user.name"], "alice")
	assertEqual(t, entry["go_url.query.key"], "handbook")
	assertEqual(t, entry["go_url.query.successful"], false)
	if _, ok := entry["event.duration"].(float64); !ok {
		t.Fatalf("event.duration is not numeric: %#v", entry["event.duration"])
	}
	if _, ok := entry["@timestamp"].(string); !ok {
		t.Fatalf("@timestamp is not a string: %#v", entry["@timestamp"])
	}
}

func TestSuccessfulQueryLogCategorization(t *testing.T) {
	var output bytes.Buffer
	logger := New(Config{JSON: true, Output: &output})
	e := echo.New()
	e.Use(logger.Middleware())
	e.GET("/query", func(c echo.Context) error {
		logger.QueueQuery(c, "handbook", true, "192.0.2.10", "")
		return c.Redirect(http.StatusTemporaryRedirect, "/target")
	})
	req := httptest.NewRequest(http.MethodGet, "/query", nil)
	req.Header.Set(echo.HeaderXRequestID, "request-123")
	e.ServeHTTP(httptest.NewRecorder(), req)

	entry := decodeFirstEntry(t, output.Bytes())
	assertEqual(t, entry["event.action"], "go_url.query")
	assertStringArray(t, entry, "event.category", "web")
	assertStringArray(t, entry, "event.type", "access")
	assertEqual(t, entry["event.outcome"], "success")
	assertEqual(t, entry["log.level"], "INFO")
	assertEqual(t, entry["http.response.status_code"], float64(http.StatusTemporaryRedirect))
	assertEqual(t, entry["source.ip"], "192.0.2.10")
	if _, ok := entry["user.name"]; ok {
		t.Errorf("unexpected user.name: %#v", entry["user.name"])
	}
}

func TestAuthenticationFailureLog(t *testing.T) {
	var output bytes.Buffer
	logger := New(Config{Output: &output})
	logger.AuthenticationFailure(context.Background(), "request-123", "oidc", "invalid_state", "203.0.113.25")

	entry := decodeEntry(t, output.Bytes())
	assertEqual(t, entry["event.action"], "audit.authentication.failure")
	assertEqual(t, entry["event.kind"], "event")
	assertEqual(t, entry["event.dataset"], "go_url.audit")
	assertStringArray(t, entry, "event.category", "authentication")
	assertStringArray(t, entry, "event.type", "user", "error")
	assertEqual(t, entry["event.outcome"], "failure")
	assertEqual(t, entry["auth.provider"], "oidc")
	assertEqual(t, entry["http.request.id"], "request-123")
	assertEqual(t, entry["error.type"], "invalid_state")
	assertEqual(t, entry["source.ip"], "203.0.113.25")
	if _, ok := entry["user.name"]; ok {
		t.Errorf("unexpected user.name on authentication failure: %#v", entry["user.name"])
	}
	for _, excluded := range []string{"password", "token", "authorization code"} {
		if strings.Contains(strings.ToLower(output.String()), excluded) {
			t.Errorf("authentication audit log contains %q: %s", excluded, output.String())
		}
	}
}

func TestAuditURLMutationIsDistinctStructuredJSON(t *testing.T) {
	var output bytes.Buffer
	logger := New(Config{Output: &output})
	logger.Audit(AuditEvent{
		Action:    AuditURLUpdate,
		Outcome:   AuditSuccess,
		RequestID: "audit-request",
		SourceIP:  "198.51.100.10",
		Provider:  "ldap",
		Username:  "alice",
		Subject:   "uid=alice,ou=people",
		URLKey:    "handbook",
	})

	entry := decodeEntry(t, output.Bytes())
	assertEqual(t, entry["event.action"], "audit.url.update")
	assertEqual(t, entry["event.kind"], "event")
	assertEqual(t, entry["event.dataset"], "go_url.audit")
	assertEqual(t, entry["event.outcome"], "success")
	assertStringArray(t, entry, "event.category", "web")
	assertStringArray(t, entry, "event.type", "change")
	assertEqual(t, entry["http.request.id"], "audit-request")
	assertEqual(t, entry["source.ip"], "198.51.100.10")
	assertEqual(t, entry["auth.provider"], "ldap")
	assertEqual(t, entry["user.name"], "alice")
	assertEqual(t, entry["user.id"], "uid=alice,ou=people")
	assertEqual(t, entry["go_url.url.key"], "handbook")
	for _, excluded := range []string{"go_url.url.url", "destination_url", "target"} {
		if _, ok := entry[excluded]; ok {
			t.Errorf("unexpected sensitive field %q in audit event", excluded)
		}
	}
}

func TestApplicationEventCannotClaimAuditClassification(t *testing.T) {
	var output bytes.Buffer
	logger := New(Config{JSON: true, Output: &output})
	logger.Event("INFO", "Application event", "application.test", "success", map[string]interface{}{
		"event.kind":    "event",
		"event.dataset": "go_url.audit",
	})

	entry := decodeEntry(t, output.Bytes())
	if _, ok := entry["event.kind"]; ok {
		t.Errorf("application event claimed audit event.kind: %#v", entry["event.kind"])
	}
	if _, ok := entry["event.dataset"]; ok {
		t.Errorf("application event claimed audit event.dataset: %#v", entry["event.dataset"])
	}
}

func TestInternalErrorIsSanitized(t *testing.T) {
	var output bytes.Buffer
	logger := New(Config{JSON: true, Output: &output})
	e := echo.New()
	e.Use(logger.Middleware())
	e.GET("/api/fail", func(c echo.Context) error {
		return errors.New("database password is secret")
	})

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fail", nil))
	entry := decodeEntry(t, output.Bytes())
	assertEqual(t, entry["log.level"], "ERROR")
	assertStringArray(t, entry, "event.category", "web")
	assertStringArray(t, entry, "event.type", "access")
	assertEqual(t, entry["event.outcome"], "failure")
	assertEqual(t, entry["error.type"], "internal_server_error")
	assertEqual(t, entry["error.message"], "Internal server error")
	if strings.Contains(output.String(), "database password") || strings.Contains(output.String(), "secret") {
		t.Errorf("internal error leaked into log: %s", output.String())
	}
}

func TestHumanReadableOutput(t *testing.T) {
	var output bytes.Buffer
	logger := New(Config{Output: &output})
	e := echo.New()
	e.Use(logger.Middleware())
	e.GET("/query", func(c echo.Context) error {
		logger.QueueQuery(c, "handbook", true, "203.0.113.25", "alice")
		return c.Redirect(http.StatusTemporaryRedirect, "/target")
	})
	req := httptest.NewRequest(http.MethodGet, "/query", nil)
	req.Header.Set(echo.HeaderXRequestID, "request-123")
	e.ServeHTTP(httptest.NewRecorder(), req)
	logger.Event("INFO", "Application stopped", "application.shutdown", "success", map[string]interface{}{
		"application.component": "http_server",
	})
	if got := output.String(); !strings.Contains(got, "INFO URL query resolved") || !strings.Contains(got, "request_id=request-123") || !strings.Contains(got, "key=handbook") || !strings.Contains(got, "status=307") || !strings.Contains(got, "source_ip=203.0.113.25") || !strings.Contains(got, "user=alice") {
		t.Errorf("unexpected human-readable output: %s", got)
	}
	if got := output.String(); !strings.Contains(got, "INFO Application stopped") || !strings.Contains(got, "event=application.shutdown") || !strings.Contains(got, "outcome=success") || !strings.Contains(got, "component=http_server") {
		t.Errorf("application event missing from human-readable output: %s", got)
	}
}

func TestApplicationEventLogs(t *testing.T) {
	tests := []struct {
		action  string
		outcome string
	}{
		{action: "application.startup", outcome: "success"},
		{action: "application.startup", outcome: "failure"},
		{action: "application.shutdown", outcome: "success"},
		{action: "application.shutdown", outcome: "failure"},
		{action: "application.panic", outcome: "failure"},
		{action: "database.schema", outcome: "success"},
		{action: "database.schema", outcome: "failure"},
		{action: "database.connection", outcome: "failure"},
		{action: "authentication", outcome: "success"},
		{action: "authentication", outcome: "failure"},
		{action: "slack.command", outcome: "success"},
		{action: "slack.command", outcome: "failure"},
		{action: "slack.bot", outcome: "success"},
		{action: "slack.bot", outcome: "failure"},
		{action: "background.task", outcome: "success"},
		{action: "background.task", outcome: "failure"},
	}

	for _, test := range tests {
		t.Run(test.action+"/"+test.outcome, func(t *testing.T) {
			var output bytes.Buffer
			logger := New(Config{JSON: true, Output: &output})
			logger.Event("INFO", "Operation completed", test.action, test.outcome, map[string]interface{}{
				"application.component": "test",
				"database.operation":    "initialize",
				"slack.operation":       "command",
				"background.task":       "test_task",
			})

			entry := decodeEntry(t, output.Bytes())
			assertEqual(t, entry["event.action"], test.action)
			assertEqual(t, entry["event.outcome"], test.outcome)
			assertEqual(t, entry["message"], "Operation completed")
			assertEqual(t, entry["service.name"], "go-url-api")
			for _, field := range []string{"@timestamp", "ecs.version", "log.level"} {
				if _, ok := entry[field]; !ok {
					t.Errorf("missing common field %q", field)
				}
			}
		})
	}
}

func decodeEntry(t *testing.T, data []byte) map[string]interface{} {
	t.Helper()
	var entry map[string]interface{}
	if err := json.Unmarshal(bytes.TrimSpace(data), &entry); err != nil {
		t.Fatalf("invalid JSON log %q: %v", data, err)
	}
	return entry
}

func decodeFirstEntry(t *testing.T, data []byte) map[string]interface{} {
	t.Helper()
	var entry map[string]interface{}
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&entry); err != nil {
		t.Fatalf("invalid JSON log %q: %v", data, err)
	}
	return entry
}

func assertEqual(t *testing.T, got, want interface{}) {
	t.Helper()
	if got != want {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func assertStringArray(t *testing.T, entry map[string]interface{}, field string, want ...string) {
	t.Helper()
	values, ok := entry[field].([]interface{})
	if !ok {
		t.Fatalf("%s = %#v, want JSON array", field, entry[field])
	}
	if len(values) != len(want) {
		t.Fatalf("%s = %#v, want %#v", field, values, want)
	}
	for i, value := range values {
		if value != want[i] {
			t.Errorf("%s[%d] = %#v, want %q", field, i, value, want[i])
		}
	}
}
