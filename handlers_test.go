package reactivesql

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"github.com/docup1/caddy-reactive-sql/internal/result"
	"github.com/docup1/caddy-reactive-sql/internal/transaction"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestWriteJSONErrorKeepsDatabaseDetailsPrivate(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeJSONError(recorder, 500, "database_error", "req-42")
	if recorder.Code != 500 {
		t.Fatalf("status=%d", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content type=%q", got)
	}
	var payload jsonError
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.Code != "database_error" || payload.Error.RequestID != "req-42" || payload.Error.Message != "Internal Server Error" {
		t.Fatalf("unexpected public error %#v", payload)
	}
}
func TestHTTPStatusMapsPostgresErrors(t *testing.T) {
	tests := []struct {
		code   string
		status int
	}{{"42501", 403}, {"23505", 409}, {"23503", 422}, {"40001", 409}, {"57014", 504}}
	for _, tt := range tests {
		if got := httpStatus(&pgconn.PgError{Code: tt.code}); got != tt.status {
			t.Errorf("SQLSTATE %s status=%d want %d", tt.code, got, tt.status)
		}
	}
	if got := httpStatus(transaction.ErrCommitUnknown); got != 503 {
		t.Fatalf("unknown commit status=%d", got)
	}
	if got := httpStatus(result.ErrNotFound); got != 404 {
		t.Fatalf("not found status=%d", got)
	}
	if got := httpStatus(registry.ErrLimit); got != http.StatusTooManyRequests {
		t.Fatalf("subscription limit status=%d", got)
	}
	if got := errorCode(registry.ErrLimit); got != "subscription_limit_exceeded" {
		t.Fatalf("subscription limit code=%q", got)
	}
	if got := errorCode(errors.New("private SQL error")); got != "internal_error" {
		t.Fatalf("error code leaked: %s", got)
	}
}
func TestSSEDefaultsAndPositiveDurationValidation(t *testing.T) {
	h := SSEHandler{Query: "SELECT 1"}
	if err := h.Validate(); err != nil {
		t.Fatal(err)
	}
	duration := caddy.Duration(0)
	h.MaxDuration = &duration
	if err := h.Validate(); err == nil {
		t.Fatal("zero max_duration accepted")
	}
}

func TestSQLHandlerRequiresExplicitNoneFor204(t *testing.T) {
	h := SQLHandler{Query: "SELECT 1", Status: http.StatusNoContent}
	if err := h.Validate(); err == nil {
		t.Fatal("204 with an implicit rows result was accepted")
	}
	h.Result = "none"
	if err := h.Validate(); err != nil {
		t.Fatalf("204 with result none rejected: %v", err)
	}
}

func TestSSEWriteTimeoutDefaultsToTenSeconds(t *testing.T) {
	h := SSEHandler{}
	if got := h.writeTimeoutDuration(); got != 10*time.Second {
		t.Fatalf("default write timeout=%s want 10s", got)
	}
}

func TestHealthHandlerLivenessAndReadiness(t *testing.T) {
	liveness := &HealthHandler{Check: "liveness"}
	rec := httptest.NewRecorder()
	_ = liveness.ServeHTTP(rec, httptest.NewRequest("GET", "/live", nil), nil)
	if rec.Code != 200 || rec.Body.String() != `{"status":"ok"}` {
		t.Fatalf("liveness response %d %s", rec.Code, rec.Body.String())
	}
	readiness := &HealthHandler{Check: "readiness"}
	rec = httptest.NewRecorder()
	_ = readiness.ServeHTTP(rec, httptest.NewRequest("GET", "/ready", nil), nil)
	if rec.Code != 503 {
		t.Fatalf("readiness without live DB status=%d", rec.Code)
	}
}
