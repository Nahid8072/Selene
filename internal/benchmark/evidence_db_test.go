package benchmark

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"selene/internal/db"
)

func TestRecoveryEvidenceDatabase(t *testing.T) {
	dsn := os.Getenv("SELENE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.OpenPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	seed, _ := newToken()
	dataset, cfg := "evidence_ds_"+seed, "evidence_cfg_"+seed
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM selene.benchmark_trials WHERE run_id IN (SELECT id FROM selene.benchmark_runs WHERE configuration_id=$1)`, cfg)
		_, _ = pool.Exec(ctx, `DELETE FROM selene.benchmark_runs WHERE configuration_id=$1`, cfg)
		_, _ = pool.Exec(ctx, `DELETE FROM selene.benchmark_configurations WHERE id=$1`, cfg)
		_, _ = pool.Exec(ctx, `DELETE FROM selene.datasets WHERE id=$1`, dataset)
	}()
	if _, err = pool.Exec(ctx, `INSERT INTO selene.datasets(id,kind,name,generator) VALUES($1,'synthetic','synthetic-overlap','{}')`, dataset); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO selene.benchmark_configurations(id,preset,protocol,arms,concurrencies,cache_states,repetitions,scope,dataset_id,seed,optimized_git_flags) VALUES($1,'demonstration',NULL,ARRAY['selene'],ARRAY[1],ARRAY['cold'],1,'full',$2,1,'[]')`, cfg, dataset); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"missing", "zero", "valid", "malformed", "incomplete", "invalid_json", "partial_append", "staged_only", "failed_worker", "lost_submission"} {
		t.Run(kind, func(t *testing.T) {
			seed, _ := newToken()
			runID := uuidFrom(seed)
			if _, err = pool.Exec(ctx, `INSERT INTO selene.benchmark_runs(id,configuration_id,dataset_id,commit_sha,name,status,preset) VALUES($1,$2,$3,'c64ed7d6635f33a8b2feaff7dcfa55677023ac7d','evidence','running','demonstration')`, runID, cfg, dataset); err != nil {
				t.Fatal(err)
			}
			data := t.TempDir()
			art, runtime := artifactDir(data, runID), runtimeDir(data, runID)
			for _, dir := range []string{art, runtime} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			svc := &Service{Pool: pool, DataDir: data}
			body := evidenceLine("")
			var want *int64
			complete := true
			failure := 0
			switch kind {
			case "zero":
				body = evidenceLine(`,"duration_ns":0`)
				want = int64ptr(0)
			case "valid", "staged_only":
				body = evidenceLine(`,"duration_ns":12000000`)
				want = int64ptr(12)
			case "malformed":
				body = evidenceLine(`,"duration_ns":"oops"`)
			case "incomplete":
				body = nil
				complete = false
			case "invalid_json":
				body = []byte("broken\n")
				complete = false
			case "partial_append":
				complete = false
			case "failed_worker":
				body = []byte(strings.Replace(string(body), "succeeded", "failed", 1))
				failure = 1
			}
			if kind == "lost_submission" {
				body = []byte(`{"arm":"selene","cache_state":"cold","concurrency":1,"repetition":1,"workers":[{"worker_index":0,"status":"failed","error_code":"content_mismatch","start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:00:00Z","duration_ns":0}]}`)
				if err := os.WriteFile(filepath.Join(runtime, "token"), []byte("test-token"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(runtime, "pending-result.json"), body, 0600); err != nil {
					t.Fatal(err)
				}
				want = int64ptr(0)
				failure = 1
			} else {
				hash, err := stageBatch(runtime, body, stageMeta{Arm: "selene", Cache: "cold", Concurrency: 1, Repetition: 1})
				if err != nil {
					t.Fatal(err)
				}
				if kind == "partial_append" {
					err = os.WriteFile(filepath.Join(art, "workers.jsonl"), body[:8], 0600)
				} else if kind != "staged_only" {
					err = appendVerified(art, runtime, body, hash)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := svc.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			var status, state string
			var source, code *string
			var latency *int64
			var workers, success, failed *int
			if err := pool.QueryRow(ctx, `SELECT status,worker_count,success_count,failure_count,provisioning_latency_ms,provisioning_latency_ms_state,provisioning_latency_ms_source,error_code FROM selene.benchmark_trials WHERE run_id=$1`, runID).Scan(&status, &workers, &success, &failed, &latency, &state, &source, &code); err != nil {
				t.Fatal(err)
			}
			if (want == nil) != (latency == nil) || want != nil && *want != *latency {
				t.Fatalf("latency=%v want=%v", latency, want)
			}
			if want == nil && (state != "unavailable" || source != nil) || want != nil && (state != "measured" || source == nil || *source != "worker_clock") {
				t.Fatal("measurement provenance wrong")
			}
			if complete {
				if workers == nil || *workers != 1 || success == nil || *success != 1-failure || failed == nil || *failed != failure || status != "succeeded" {
					t.Fatal("outcomes incorrect")
				}
			} else if workers != nil || success != nil || failed != nil || status != "failed" || code == nil || *code != Interrupted {
				t.Fatal("incomplete outcomes invented")
			}
			before, _ := os.ReadFile(filepath.Join(art, "workers.jsonl"))
			summary, _ := os.ReadFile(filepath.Join(art, "summary.json"))
			var report struct {
				Trials []map[string]any `json:"trials"`
			}
			if json.Unmarshal(summary, &report) != nil || len(report.Trials) != 1 {
				t.Fatal("missing recovered summary")
			}
			if want == nil && report.Trials[0]["sum_worker_interval_ms"] != nil {
				t.Fatal("unavailable summary measurement invented")
			}
			if kind == "lost_submission" && report.Trials[0]["workspace_batch_ms"] != nil {
				t.Fatal("missing batch duration became zero")
			}
			for i := 0; i < 2; i++ {
				if err := svc.Recover(ctx); err != nil {
					t.Fatal(err)
				}
			}
			after, _ := os.ReadFile(filepath.Join(art, "workers.jsonl"))
			afterSummary, _ := os.ReadFile(filepath.Join(art, "summary.json"))
			if !bytes.Equal(before, after) || !bytes.Equal(summary, afterSummary) {
				t.Fatal("repeated recovery changed terminal artifacts")
			}
			var count int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.benchmark_trials WHERE run_id=$1`, runID).Scan(&count); err != nil || count != 1 {
				t.Fatal("duplicate recovery")
			}
			if complete && kind != "lost_submission" && !bytes.Equal(after, body) {
				t.Fatal("worker evidence changed")
			}
			if kind == "lost_submission" {
				var row workerLine
				if json.Unmarshal(bytes.TrimSpace(after), &row) != nil || row.Error != "content_mismatch" {
					t.Fatal("failed worker not visible")
				}
			}
		})
	}
}
