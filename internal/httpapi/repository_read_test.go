package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"selene/internal/db"
	"selene/internal/refresh"
	"selene/internal/register"
)

func TestRepositoryReadErrors(t *testing.T) {
	h := Handler{Register: &register.Service{}, Sync: &refresh.Service{}}
	cases := []struct {
		path   string
		status int
		code   string
	}{
		{"/api/v1/repositories", http.StatusInternalServerError, register.NotPersisted},
		{"/api/v1/repositories?page=0", http.StatusBadRequest, register.PageOutOfRange},
		{"/api/v1/repositories/bad.id", http.StatusNotFound, register.NotFound},
		{"/api/v1/repositories/missing/cache", http.StatusInternalServerError, refresh.NotPersisted},
		{"/api/v1/repositories/missing/refs?page_size=101", http.StatusBadRequest, refresh.PageOutOfRange},
		{"/api/v1/cache", http.StatusInternalServerError, refresh.NotPersisted},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("X-Correlation-ID", "read-err")
		h.Routes().ServeHTTP(rec, req)
		if rec.Code != tc.status || decodeErr(t, rec).Code != tc.code {
			t.Fatalf("%s = %d %s", tc.path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), `:\`) || strings.Contains(rec.Body.String(), "/tmp") || strings.Contains(rec.Body.String(), "secret") {
			t.Fatalf("%s leaked %s", tc.path, rec.Body.String())
		}
	}
}

func TestRepositoryReadRoundTrip(t *testing.T) {
	pool := repoPool(t)
	ctx := context.Background()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	h := Handler{
		Register: &register.Service{
			DataDir: data,
			Pool:    pool,
			Lookup: func(context.Context, string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("1.1.1.1")}, nil
			},
			Begin: pool.Begin,
		},
		Sync: &refresh.Service{DataDir: data, Pool: pool},
	}
	remote := "https://example.com/chi-read-" + strconv.FormatInt(time.Now().UnixNano(), 36) + ".git"
	created := postRepo(t, h, `{"name":"chi-read","default_branch":"main","remote_url":"`+remote+`"}`, "read-create")
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
	var repo register.Repository
	if err := json.Unmarshal(created.Body.Bytes(), &repo); err != nil {
		t.Fatal(err)
	}

	list := getJSON(t, h, "/api/v1/repositories?page=1&page_size=20", "read-list")
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), data) || strings.Contains(list.Body.String(), "cache_path") {
		t.Fatalf("list = %d leaked a path", list.Code)
	}
	one := getJSON(t, h, "/api/v1/repositories/"+repo.ID, "read-one")
	if one.Code != http.StatusOK || !strings.Contains(one.Body.String(), `"provider":"other"`) || strings.Contains(one.Body.String(), data) {
		t.Fatalf("get = %s", one.Body.String())
	}
	missing := getJSON(t, h, "/api/v1/repositories/missing-repo", "read-miss")
	if missing.Code != http.StatusNotFound || decodeErr(t, missing).Code != register.NotFound {
		t.Fatalf("missing = %d %s", missing.Code, missing.Body.String())
	}
	cache := getJSON(t, h, "/api/v1/repositories/"+repo.ID+"/cache", "read-cache")
	if cache.Code != http.StatusOK || !strings.Contains(cache.Body.String(), `"object_count":null`) || !strings.Contains(cache.Body.String(), `"freshness":"unavailable"`) || strings.Contains(cache.Body.String(), data) {
		t.Fatalf("cache = %s", cache.Body.String())
	}
	refs := getJSON(t, h, "/api/v1/repositories/"+repo.ID+"/refs", "read-refs")
	if refs.Code != http.StatusOK || !strings.Contains(refs.Body.String(), `"total":0`) {
		t.Fatalf("refs = %s", refs.Body.String())
	}
	rollup := getJSON(t, h, "/api/v1/cache", "read-rollup")
	if rollup.Code != http.StatusOK || !strings.Contains(rollup.Body.String(), `"hit_count":null`) || !strings.Contains(rollup.Body.String(), `"measurement_source":"unavailable"`) || strings.Contains(rollup.Body.String(), data) {
		t.Fatalf("rollup = %s", rollup.Body.String())
	}

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	work := t.TempDir()
	gitRun(t, work, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("selene\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, work, "add", "README.md")
	gitRun(t, work, "-c", "user.name=Selene Test", "-c", "user.email=test@example.com", "commit", "-m", "pin chi read")
	mirror := filepath.Join(data, "repos", repo.ID+".git")
	if err := os.MkdirAll(filepath.Dir(mirror), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, data, "clone", "--bare", work, mirror)
	live := getJSON(t, h, "/api/v1/repositories/"+repo.ID+"/refs?page_size=10", "read-live-refs")
	if live.Code != http.StatusOK || !strings.Contains(live.Body.String(), "refs/heads/main") || strings.Contains(live.Body.String(), data) || strings.Contains(live.Body.String(), work) {
		t.Fatalf("live refs = %d %s", live.Code, live.Body.String())
	}
	commits := getJSON(t, h, "/api/v1/repositories/"+repo.ID+"/commits", "read-commits")
	if commits.Code != http.StatusOK || !strings.Contains(commits.Body.String(), "pin chi read") || strings.Contains(commits.Body.String(), data) {
		t.Fatalf("commits = %s", commits.Body.String())
	}
}

func getJSON(t *testing.T, h Handler, path, correlation string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-Correlation-ID", correlation)
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	return rec
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Selene Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Selene Test", "GIT_COMMITTER_EMAIL=test@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s failed: %s", strings.Join(args, " "), out)
	}
}
