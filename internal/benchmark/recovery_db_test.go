package benchmark

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"selene/internal/config"
	"selene/internal/db"
)

func TestRecoveryInsertsAppendedBatchOnce(t *testing.T) {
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
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	runID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1"
	data := t.TempDir()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM selene.benchmark_trials WHERE run_id=$1`, runID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM selene.benchmark_runs WHERE id=$1`, runID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM selene.benchmark_configurations WHERE id='configuration_recovery_probe'`)
		_, _ = pool.Exec(context.Background(), `DELETE FROM selene.datasets WHERE id='dataset_recovery_probe'`)
	})
	if _, err := pool.Exec(ctx, `
		INSERT INTO selene.datasets (id, kind, name, generator)
		VALUES ('dataset_recovery_probe', 'synthetic', 'synthetic-overlap', '{"file_count":1,"file_size_bytes":1,"history_depth":1,"binary_text_ratio":0,"shared_path_overlap":0,"seed":1}'::jsonb)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO selene.benchmark_configurations (
			id, preset, protocol, arms, concurrencies, cache_states, repetitions, scope,
			dataset_id, seed, optimized_git_flags
		) VALUES (
			'configuration_recovery_probe', 'demonstration', NULL, ARRAY['selene'], ARRAY[1], ARRAY['cold'], 1, 'full',
			'dataset_recovery_probe', 1, '[]'::jsonb
		)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO selene.benchmark_runs
			(id, configuration_id, dataset_id, commit_sha, name, status, preset, started_at)
		VALUES ($1, 'configuration_recovery_probe', 'dataset_recovery_probe',
			'c64ed7d6635f33a8b2feaff7dcfa55677023ac7d', 'recovery-probe', 'running', 'demonstration', now())`, runID); err != nil {
		t.Fatal(err)
	}
	art := artifactDir(data, runID)
	runtime := runtimeDir(data, runID)
	if err := os.MkdirAll(art, 0o750); err != nil || os.MkdirAll(runtime, 0o750) != nil {
		t.Fatal(err)
	}
	line := []byte("{\"arm\":\"selene\",\"cache_state\":\"cold\",\"concurrency\":1,\"repetition\":1,\"worker_index\":0,\"status\":\"succeeded\"}\n")
	if err := os.WriteFile(filepath.Join(art, "workers.jsonl"), nil, 0o640); err != nil {
		t.Fatal(err)
	}
	hash, err := stageBatch(runtime, line, stageMeta{Arm: "selene", Cache: "cold", Concurrency: 1, Repetition: 1, Offset: 0})
	if err != nil {
		t.Fatal(err)
	}
	if err := appendVerified(art, runtime, line, hash); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Pool: pool, DataDir: data}
	if err := svc.repairRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	var trials int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.benchmark_trials WHERE run_id=$1`, runID).Scan(&trials); err != nil {
		t.Fatal(err)
	}
	if trials != 1 {
		t.Fatalf("trials %d", trials)
	}
	before, err := os.ReadFile(filepath.Join(art, "workers.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.repairRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if err := svc.repairRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(art, "workers.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) || string(after) != string(line) {
		t.Fatalf("workers changed %q", after)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.benchmark_trials WHERE run_id=$1`, runID).Scan(&trials); err != nil {
		t.Fatal(err)
	}
	if trials != 1 {
		t.Fatalf("duplicate trials %d", trials)
	}
}
