package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetHealthz(t *testing.T) {
	called := false
	h := Handler{Ready: func(context.Context) error {
		called = true
		return context.Canceled
	}}
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("X-Correlation-ID", "healthz-regression")
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("X-Correlation-ID"); got != "healthz-regression" {
		t.Fatalf("header = %q", got)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "up" || body["correlation_id"] != "healthz-regression" {
		t.Fatalf("body = %#v", body)
	}
	if called {
		t.Fatal("healthz called the database check")
	}

	direct := httptest.NewRecorder()
	writeJSON(direct, http.StatusOK, "healthz-regression", map[string]string{
		"status":         "up",
		"correlation_id": "healthz-regression",
	})
	if direct.Header().Get("X-Correlation-ID") != "healthz-regression" {
		t.Fatal("writeJSON dropped the correlation header")
	}
}

func TestReadyz(t *testing.T) {
	h := Handler{Ready: func(context.Context) error { return context.Canceled }}
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	req.Header.Set("X-Correlation-ID", "ready-down")
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
	assertReady(t, rec, "not_ready", "down")

	h.Ready = func(context.Context) error { return nil }
	rec = httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	assertReady(t, rec, "ready", "up")
}

func TestOnlyHealthRoutes(t *testing.T) {
	h := Handler{}
	for _, path := range []string{"/api/v1/config", "/api/v1/metrics", "/api/v1/security/keys"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.Routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/repositories", nil)
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET /api/v1/repositories status = %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/benchmarks", nil)
	rec = httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/v1/benchmarks status = %d", rec.Code)
	}
}

func assertReady(t *testing.T, rec *httptest.ResponseRecorder, status, check string) {
	t.Helper()
	var body struct {
		Status string `json:"status"`
		Checks []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != status || len(body.Checks) != 1 || body.Checks[0].Name != "database" || body.Checks[0].Status != check {
		t.Fatalf("body = %#v", body)
	}
}
