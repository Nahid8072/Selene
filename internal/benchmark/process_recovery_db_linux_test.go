//go:build linux

package benchmark

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"selene/internal/db"
)

func TestProcessRecoveryDatabaseFinalizationWaitsForExit(t *testing.T) {
	dsn := os.Getenv("SELENE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := db.OpenPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	seed, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	dataset, configuration, operation := "process_dataset_"+seed, "process_config_"+seed, "process_op_"+seed
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cleanup, `DELETE FROM selene.operations WHERE id=$1`, operation)
		_, _ = pool.Exec(cleanup, `DELETE FROM selene.benchmark_runs WHERE id=$1`, testProcessRun)
		_, _ = pool.Exec(cleanup, `DELETE FROM selene.benchmark_configurations WHERE id=$1`, configuration)
		_, _ = pool.Exec(cleanup, `DELETE FROM selene.datasets WHERE id=$1`, dataset)
	})
	if _, err := pool.Exec(ctx, `INSERT INTO selene.datasets (id,kind,name,generator) VALUES ($1,'synthetic','synthetic-overlap','{}'::jsonb)`, dataset); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO selene.benchmark_configurations
		(id,preset,protocol,arms,concurrencies,cache_states,repetitions,scope,dataset_id,seed,optimized_git_flags)
		VALUES ($1,'demonstration',NULL,ARRAY['selene'],ARRAY[1],ARRAY['cold'],1,'full',$2,1,'[]'::jsonb)`, configuration, dataset); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO selene.benchmark_runs (id,configuration_id,dataset_id,commit_sha,name,status,preset,started_at)
		VALUES ($1,$2,$3,'c64ed7d6635f33a8b2feaff7dcfa55677023ac7d','process-test','running','demonstration',now())`, testProcessRun, configuration, dataset); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO selene.operations (id,type,status,benchmark_run_id,correlation_id,started_at)
		VALUES ($1,'benchmark_run','running',$2,'process-test',now())`, operation, testProcessRun); err != nil {
		t.Fatal(err)
	}
	data := processTestRoot(t)
	rec := testProcessRecord()
	putProcessRecord(t, data, rec)
	supervisor, fake := fakeSupervisor(rec)
	fake.ignoreTerm = true
	fake.ignoreKill = true
	svc := &Service{Pool: pool, DataDir: data}
	if err := svc.recoverProcesses(ctx, supervisor.recover); !errors.Is(err, errProcessReconciliation) {
		t.Fatal("unconfirmed exit did not block finalization")
	}
	assertStatus := func(want string) {
		t.Helper()
		var runStatus, opStatus string
		if err := pool.QueryRow(ctx, `SELECT status FROM selene.benchmark_runs WHERE id=$1`, testProcessRun).Scan(&runStatus); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT status FROM selene.operations WHERE id=$1`, operation).Scan(&opStatus); err != nil {
			t.Fatal(err)
		}
		if runStatus != want || opStatus != want {
			t.Fatalf("run/operation = %s/%s; want %s", runStatus, opStatus, want)
		}
	}
	assertStatus("running")
	fake.ignoreTerm = false
	fake.ignoreKill = false
	if err := svc.recoverProcesses(ctx, supervisor.recover); err != nil {
		t.Fatal(err)
	}
	assertStatus("failed")
	if len(fake.members) != 0 {
		t.Fatal("finalized while process remained")
	}
}
