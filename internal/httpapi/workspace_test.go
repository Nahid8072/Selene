//go:build linux

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"selene/internal/config"
	"selene/internal/db"
	"selene/internal/workspace"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestWorkspaceAPICorrelation(t *testing.T) {
	raw := os.Getenv("SELENE_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	if err := config.ValidateDatabaseURL(raw); err != nil {
		t.Fatal(err)
	}
	pool, err := db.OpenPool(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	dir := t.TempDir()
	repoID, tip := seedAPIRepo(t, pool, dir)
	svc := &workspace.Service{Pool: pool, DataDir: dir, Root: context.Background()}
	handler := Handler{Workspaces: svc}
	payload, _ := json.Marshal(map[string]string{"repository_id": repoID, "commit_sha": tip, "name": "api"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces", strings.NewReader(string(payload)))
	req.Header.Set("X-Correlation-ID", "corr-workspace")
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Correlation-ID") != "corr-workspace" {
		t.Fatal(rec.Header().Get("X-Correlation-ID"))
	}
	var accepted struct {
		OperationID string `json:"operation_id"`
		WorkspaceID string `json:"workspace_id"`
		Correlation string `json:"correlation_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.Correlation != "corr-workspace" || accepted.WorkspaceID == "" {
		t.Fatalf("%+v", accepted)
	}
	waitAPI(t, pool, accepted.WorkspaceID)
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/operations/"+accepted.OperationID, nil)
	getReq.Header.Set("X-Correlation-ID", "corr-poll")
	getRec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `"status":"succeeded"`) {
		t.Fatalf("%d %s", getRec.Code, getRec.Body.String())
	}
	if getRec.Header().Get("X-Correlation-ID") != "corr-poll" {
		t.Fatal(getRec.Header().Get("X-Correlation-ID"))
	}
	one := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+accepted.WorkspaceID, nil)
	one.Header.Set("X-Correlation-ID", "corr-one")
	oneRec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(oneRec, one)
	if oneRec.Code != http.StatusOK || strings.Contains(oneRec.Body.String(), dir) || !strings.Contains(oneRec.Body.String(), tip) {
		t.Fatalf("%d %s", oneRec.Code, oneRec.Body.String())
	}
}

func seedAPIRepo(t *testing.T, pool *pgxpool.Pool, dataDir string) (string, string) {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(t.TempDir(), "src")
	mirror := filepath.Join(dataDir, "repos", id+".git")
	if err := os.MkdirAll(filepath.Dir(mirror), 0o750); err != nil {
		t.Fatal(err)
	}
	apiGit(t, "", "init", "--bare", mirror)
	apiGit(t, "", "init", work)
	if err := os.WriteFile(filepath.Join(work, "README"), []byte("one"), 0o640); err != nil {
		t.Fatal(err)
	}
	apiGit(t, work, "add", "README")
	apiGit(t, work, "commit", "-m", "one")
	apiGit(t, work, "remote", "add", "origin", mirror)
	apiGit(t, work, "push", "origin", "HEAD:refs/heads/main")
	tip := strings.TrimSpace(apiGitOut(t, mirror))
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO selene.repositories
			(id, name, remote_url, provider, default_branch, status, cached_commit, cache_path)
		VALUES ($1, $2, $3, 'other', 'main', 'ready', $4, $5)`,
		id, id, "https://example.com/"+id+".git", tip, "repos/"+id+".git"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO selene.cache_entries
			(repository_id, state, object_format, object_count, object_count_source, disk_bytes, disk_bytes_source, lease_count)
		VALUES ($1, 'ready', 'sha1', NULL, 'unavailable', NULL, 'unavailable', 0)`, id); err != nil {
		t.Fatal(err)
	}
	return id, tip
}

func waitAPI(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var status string
		err := pool.QueryRow(context.Background(), `SELECT status FROM selene.workspaces WHERE id = $1`, id).Scan(&status)
		if err == nil && status == "ready" {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("workspace was not ready")
}

func apiGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := []string{"-c", "user.name=Selene", "-c", "user.email=selene@example.com", "-c", "commit.gpgsign=false"}
	if dir != "" {
		full = append([]string{"-C", dir}, full...)
	}
	cmd := exec.Command("git", append(full, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func apiGitOut(t *testing.T, mirror string) string {
	t.Helper()
	cmd := exec.Command("git", "--git-dir", mirror, "rev-parse", "refs/heads/main")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
