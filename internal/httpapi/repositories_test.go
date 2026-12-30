package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"selene/internal/config"
	"selene/internal/db"
	"selene/internal/register"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCreateRepositoryHTTP(t *testing.T) {
	data := t.TempDir()
	h := Handler{Register: &register.Service{
		DataDir: data,
		Lookup: func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("8.8.8.8")}, nil
		},
	}}
	secret := "super-secret-token"
	rec := postRepo(t, h, `{"name":"React","default_branch":"main","remote_url":"https://user:`+secret+`@example.com/a.git"}`, "http-1")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", rec.Code)
	}
	apiErr := decodeErr(t, rec)
	if apiErr.Code != "credentials_not_accepted" || apiErr.Message != apiErr.Code || apiErr.CorrelationID != "http-1" {
		t.Fatalf("error = %#v", apiErr)
	}
	if rec.Header().Get("X-Correlation-ID") != "http-1" {
		t.Fatal("missing correlation header")
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), data) || strings.Contains(rec.Body.String(), "://") {
		t.Fatal("response leaked a credential, URL, or filesystem path")
	}

	rec = postRepo(t, h, "", "http-2")
	if rec.Code != http.StatusBadRequest || decodeErr(t, rec).Code != register.InvalidRequestBody {
		t.Fatalf("empty = %d %s", rec.Code, rec.Body.String())
	}
	rec = postRepo(t, h, `{"access_token":"x","id":"nope"}`, "http-3")
	if rec.Code != http.StatusBadRequest || decodeErr(t, rec).Code != register.CredentialsNotAccepted {
		t.Fatalf("credential = %d %s", rec.Code, rec.Body.String())
	}

	health := httptest.NewRecorder()
	h.Routes().ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if health.Code != http.StatusOK {
		t.Fatalf("healthz = %d", health.Code)
	}
	get := httptest.NewRecorder()
	h.Routes().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/v1/repositories", nil))
	if get.Code != http.StatusInternalServerError || decodeErr(t, get).Code != register.NotPersisted {
		t.Fatalf("list = %d %s", get.Code, get.Body.String())
	}
	if strings.Contains(get.Body.String(), secret) || strings.Contains(get.Body.String(), data) {
		t.Fatal("list leaked a credential or filesystem path")
	}
}

func TestCreateRepositoryPersistsWithoutMirror(t *testing.T) {
	pool := repoPool(t)
	ctx := context.Background()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	h := Handler{Register: &register.Service{
		DataDir: data,
		Lookup: func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("1.1.1.1")}, nil
		},
		Begin: pool.Begin,
	}}
	rec := postRepo(t, h, `{"name":"Public","default_branch":"main","remote_url":"https://example.com/public-`+time.Now().UTC().Format("150405.000000000")+`.git"}`, "persist-1")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["cache_path"]; ok {
		t.Fatal("response includes cache_path")
	}
	if _, ok := payload["path"]; ok {
		t.Fatal("response includes path")
	}
	if strings.Contains(rec.Body.String(), data) {
		t.Fatal("response includes the data directory")
	}
	if payload["status"] != "registered" || payload["provider"] != "other" || payload["correlation_id"] != "persist-1" {
		t.Fatalf("payload = %#v", payload)
	}
	if _, err := os.Stat(filepath.Join(data, "repos")); !os.IsNotExist(err) {
		t.Fatal("registration created repos")
	}
}

func postRepo(t *testing.T, h Handler, body, correlation string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/repositories", strings.NewReader(body))
	req.Header.Set("X-Correlation-ID", correlation)
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	return rec
}

type apiError struct {
	Code          string `json:"code"`
	Message       string `json:"message"`
	CorrelationID string `json:"correlation_id"`
}

func decodeErr(t *testing.T, rec *httptest.ResponseRecorder) apiError {
	t.Helper()
	var envelope struct {
		Error apiError `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Error
}

func repoPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	raw := os.Getenv("SELENE_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	if err := config.ValidateDatabaseURL(raw); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := db.OpenPool(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}
