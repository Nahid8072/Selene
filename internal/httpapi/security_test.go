package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGetSecurity(t *testing.T) {
	called := false
	h := Handler{Ready: func(context.Context) error {
		called = true
		return nil
	}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security", nil)
	req.Header.Set("X-Correlation-ID", "security-live")
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("content type = %q", rec.Header().Get("Content-Type"))
	}
	if got := rec.Header().Get("X-Correlation-ID"); got != "security-live" {
		t.Fatalf("header = %q", got)
	}
	if called {
		t.Fatal("security called the database check")
	}

	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 7 {
		t.Fatalf("field count = %d body = %s", len(raw), rec.Body.Bytes())
	}
	want := map[string]string{
		"enforcement":            "not_enforced",
		"iam":                    "deferred",
		"api_keys":               "deferred",
		"enterprise_credentials": "deferred",
		"email":                  "deferred",
		"webhooks":               "deferred",
		"correlation_id":         "security-live",
	}
	for name, value := range want {
		got, ok := raw[name]
		if !ok {
			t.Fatalf("missing %s", name)
		}
		text, ok := got.(string)
		if !ok {
			t.Fatalf("%s type = %T", name, got)
		}
		if text != value {
			t.Fatalf("%s = %q", name, text)
		}
	}
}

func TestGetSecurityNeedsNoCredential(t *testing.T) {
	secret := "not-a-real-credential"
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("X-API-Key", secret)
	rec := httptest.NewRecorder()
	Handler{}.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatal("response copied a credential")
	}
	for _, fragment := range []string{`:\`, `C:\`, `/var/`, `/home/`, `/mnt/`} {
		if strings.Contains(rec.Body.String(), fragment) {
			t.Fatalf("response contains a path fragment %q", fragment)
		}
	}
}

func TestGetSecurityGeneratesCorrelationID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security", nil)
	req.Header.Set("X-Correlation-ID", strings.Repeat("a", 129))
	rec := httptest.NewRecorder()
	Handler{}.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	header := rec.Header().Get("X-Correlation-ID")
	if header == "" || header == strings.Repeat("a", 129) {
		t.Fatalf("header = %q", header)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["correlation_id"] != header {
		t.Fatalf("body id = %q header = %q", body["correlation_id"], header)
	}
	if strings.Contains(header, "/") || strings.Contains(header, `\`) {
		t.Fatalf("generated id looks like a path: %q", header)
	}
}
