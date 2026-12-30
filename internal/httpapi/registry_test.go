package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"selene/internal/config"
	"selene/internal/db"
	"selene/internal/register"
	"selene/internal/registry"
)

func TestDatasetAndConfigurationRegistry(t *testing.T) {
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
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		DELETE FROM selene.benchmark_configurations
		WHERE dataset_id IN ('repo_react','repo_kubernetes','repo_linux','repo_vscode','dataset_synthetic_overlap')
		   OR id IN ('configuration_research_react','configuration_research_kubernetes','configuration_demonstration','configuration_demonstration_noseed','configuration_missing_dataset')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		DELETE FROM selene.datasets
		WHERE id IN ('repo_react','repo_kubernetes','repo_linux','repo_vscode','dataset_synthetic_overlap')`); err != nil {
		t.Fatal(err)
	}
	var beforeDatasets, beforeOps, beforeRuns int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.datasets`).Scan(&beforeDatasets); err != nil {
		t.Fatal(err)
	}
	handler := Handler{
		Register: &register.Service{DataDir: t.TempDir(), Begin: pool.Begin},
		Registry: &registry.Service{Pool: pool},
	}
	var afterDatasets int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.datasets`).Scan(&afterDatasets); err != nil {
		t.Fatal(err)
	}
	if afterDatasets != beforeDatasets {
		t.Fatal("startup seeded a dataset")
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.operations`).Scan(&beforeOps); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.benchmark_runs`).Scan(&beforeRuns); err != nil {
		t.Fatal(err)
	}

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	repos := map[string]string{}
	for _, item := range []struct{ name, host string }{
		{"react", "192.0.2.10"},
		{"kubernetes", "192.0.2.11"},
		{"linux", "192.0.2.12"},
		{"vscode", "192.0.2.13"},
	} {
		body := `{"name":"` + item.name + `","remote_url":"https://` + item.host + `/` + item.name + `-` + suffix + `.git","default_branch":"main","provider":"other"}`
		rec := postJSON(t, handler, http.MethodPost, "/api/v1/repositories", body, "reg-"+item.name)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s status %d %s", item.name, rec.Code, rec.Body.String())
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
			t.Fatal(err)
		}
		repos[item.name] = created.ID
	}
	rec := postJSON(t, handler, http.MethodPost, "/api/v1/datasets", `{"id":"repo_linux","kind":"public_repository","name":"linux","repository_id":"11111111-1111-4111-8111-111111111111"}`, "ds-miss")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"not_found"`) {
		t.Fatalf("missing repo %d %s", rec.Code, rec.Body.String())
	}
	public := []struct{ id, name, key string }{
		{"repo_react", "react", "react"},
		{"repo_kubernetes", "kubernetes", "kubernetes"},
		{"repo_linux", "linux", "linux"},
		{"repo_vscode", "vscode", "vscode"},
	}
	for _, item := range public {
		body := `{"id":"` + item.id + `","kind":"public_repository","name":"` + item.name + `","repository_id":"` + repos[item.key] + `","commit_sha":null,"generator":null}`
		rec := postJSON(t, handler, http.MethodPost, "/api/v1/datasets", body, "ds-"+item.id)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s status %d %s", item.id, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("X-Correlation-ID") != "ds-"+item.id || !strings.Contains(rec.Body.String(), `"commit_sha":null`) {
			t.Fatalf("%s body %s", item.id, rec.Body.String())
		}
	}
	synthetic := `{
		"id":"dataset_synthetic_overlap","kind":"synthetic","name":"synthetic-overlap",
		"repository_id":null,"commit_sha":null,
		"generator":{"file_count":9007199254740993,"file_size_bytes":128,"history_depth":2,"binary_text_ratio":0.25,"shared_path_overlap":0.5,"seed":7}
	}`
	rec = postJSON(t, handler, http.MethodPost, "/api/v1/datasets", synthetic, "ds-syn")
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "9007199254740993") {
		t.Fatalf("synthetic %d %s", rec.Code, rec.Body.String())
	}
	pinned := strings.Replace(synthetic, `"commit_sha":null`, `"commit_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, 1)
	rec = postJSON(t, handler, http.MethodPost, "/api/v1/datasets", pinned, "ds-pin")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"invalid_commit_sha"`) {
		t.Fatalf("pin %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, handler, http.MethodPost, "/api/v1/datasets", `{"id":"repo_react","kind":"public_repository","name":"react","repository_id":"`+repos["react"]+`"}`, "ds-dup")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"resource_already_exists"`) {
		t.Fatalf("dup %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, handler, http.MethodPost, "/api/v1/datasets", `{"id":"dataset_synthetic_overlap","kind":"synthetic","name":"synthetic-overlap","repository_id":"`+repos["react"]+`","generator":{"file_count":1,"file_size_bytes":1,"history_depth":1,"binary_text_ratio":0,"shared_path_overlap":0,"seed":1}}`, "ds-rel")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("synthetic repository %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, handler, http.MethodGet, "/api/v1/datasets/repo_react", "", "ds-get")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), repos["react"]) || rec.Header().Get("X-Correlation-ID") != "ds-get" {
		t.Fatalf("get %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, handler, http.MethodGet, "/api/v1/datasets/missing-dataset", "", "ds-404")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown %d", rec.Code)
	}
	rec = postJSON(t, handler, http.MethodGet, "/api/v1/datasets?page=1&page_size=2", "", "ds-page")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"page_size":2`) {
		t.Fatalf("page %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, handler, http.MethodGet, "/api/v1/datasets?page=0", "", "ds-badpage")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "page_out_of_range") {
		t.Fatalf("bad page %d %s", rec.Code, rec.Body.String())
	}

	research := func(id, dataset string) string {
		return `{
			"id":"` + id + `","preset":"research","protocol":"foundation-07",
			"arms":["standard_git","optimized_git","selene"],
			"concurrencies":[1,5,10,25,50,100],"cache_states":["cold","warm"],
			"repetitions":5,"scope":"full","dataset_id":"` + dataset + `",
			"commit_sha":null,"seed":null,"optimized_git_flags":["--filter=blob:none"]
		}`
	}
	for _, item := range []struct{ id, dataset string }{
		{"configuration_research_react", "repo_react"},
		{"configuration_research_kubernetes", "repo_kubernetes"},
	} {
		rec = postJSON(t, handler, http.MethodPost, "/api/v1/benchmark-configurations", research(item.id, item.dataset), "cfg-"+item.id)
		if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "50,100") || !strings.Contains(rec.Body.String(), `"--filter=blob:none"`) {
			t.Fatalf("%s %d %s", item.id, rec.Code, rec.Body.String())
		}
		got := postJSON(t, handler, http.MethodGet, "/api/v1/benchmark-configurations/"+item.id, "", "cfg-get-"+item.id)
		if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), item.dataset) || got.Header().Get("X-Correlation-ID") != "cfg-get-"+item.id {
			t.Fatalf("get %s %d %s", item.id, got.Code, got.Body.String())
		}
	}
	demo := `{
		"id":"configuration_demonstration","preset":"demonstration","protocol":null,
		"arms":["standard_git","selene"],"concurrencies":[1,10,25,50,100],
		"cache_states":["cold","warm"],"repetitions":3,"scope":"full",
		"dataset_id":"dataset_synthetic_overlap","commit_sha":null,"seed":11,
		"optimized_git_flags":[]
	}`
	rec = postJSON(t, handler, http.MethodPost, "/api/v1/benchmark-configurations", demo, "cfg-demo")
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"seed":11`) {
		t.Fatalf("demo %d %s", rec.Code, rec.Body.String())
	}
	noSeed := strings.Replace(demo, `"seed":11`, `"seed":null`, 1)
	noSeed = strings.Replace(noSeed, `"id":"configuration_demonstration"`, `"id":"configuration_demonstration_noseed"`, 1)
	rec = postJSON(t, handler, http.MethodPost, "/api/v1/benchmark-configurations", noSeed, "cfg-noseed")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing seed %d %s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, handler, http.MethodPost, "/api/v1/benchmark-configurations", research("configuration_research_react", "repo_react"), "cfg-dup")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"resource_already_exists"`) {
		t.Fatalf("cfg dup %d %s", rec.Code, rec.Body.String())
	}
	missing := strings.Replace(research("configuration_missing_dataset", "repo_react"), `"dataset_id":"repo_react"`, `"dataset_id":"missing_dataset"`, 1)
	rec = postJSON(t, handler, http.MethodPost, "/api/v1/benchmark-configurations", missing, "cfg-miss")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing dataset %d %s", rec.Code, rec.Body.String())
	}
	var afterOps, afterRuns int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.operations`).Scan(&afterOps); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.benchmark_runs`).Scan(&afterRuns); err != nil {
		t.Fatal(err)
	}
	if afterOps != beforeOps || afterRuns != beforeRuns {
		t.Fatalf("operations %d->%d runs %d->%d", beforeOps, afterOps, beforeRuns, afterRuns)
	}
}

func postJSON(t *testing.T, handler Handler, method, path, body, correlation string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-Correlation-ID", correlation)
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, req)
	return rec
}
