package db

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"selene/internal/config"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMigrationSchema(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if err := MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := Ready(ctx, pool); err != nil {
		t.Fatal(err)
	}

	var versionNum int
	if err := pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&versionNum); err != nil {
		t.Fatal(err)
	}
	if versionNum/10000 != 16 {
		t.Fatalf("server major = %d", versionNum/10000)
	}
	var schemaVersion int
	if err := pool.QueryRow(ctx, `SELECT selene.schema_version()`).Scan(&schemaVersion); err != nil {
		t.Fatal(err)
	}
	if schemaVersion != ExpectedSchemaVersion {
		t.Fatalf("schema version = %d", schemaVersion)
	}

	rows, err := pool.Query(ctx, `
		SELECT table_name
		FROM information_schema.tables
		WHERE table_schema = 'selene' AND table_type = 'BASE TABLE'
		ORDER BY table_name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	want := []string{
		"benchmark_configurations",
		"benchmark_runs",
		"benchmark_trials",
		"cache_entries",
		"cache_leases",
		"datasets",
		"operation_events",
		"operations",
		"repositories",
		"workspaces",
	}
	if len(tables) != len(want) {
		t.Fatalf("tables = %v", tables)
	}
	for i := range want {
		if tables[i] != want[i] {
			t.Fatalf("tables = %v", tables)
		}
	}

	var forbidden int
	if err := pool.QueryRow(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = 'selene'
		  AND column_name IN ('cache_lease_id', 'speedup')`).Scan(&forbidden); err != nil {
		t.Fatal(err)
	}
	if forbidden != 0 {
		t.Fatalf("forbidden columns = %d", forbidden)
	}

	assertColumnsAbsent(t, ctx, pool, "repositories_public", "cache_path")
	assertColumnsAbsent(t, ctx, pool, "workspaces_public", "path")

	for _, name := range []string{"cache_leases_failed_workspace_cleanup", "workspaces_failed_workspace_cleanup"} {
		var deferrable, initdeferred bool
		if err := pool.QueryRow(ctx, `
			SELECT tgdeferrable, tginitdeferred
			FROM pg_trigger
			WHERE tgname = $1`, name).Scan(&deferrable, &initdeferred); err != nil {
			t.Fatal(err)
		}
		if !deferrable || !initdeferred {
			t.Fatalf("%s deferrable=%v initdeferred=%v", name, deferrable, initdeferred)
		}
	}
}

func TestFailedWorkspaceLeaseCleanup(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if err := MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	clearFixture(t, ctx, pool)

	t.Run("valid_failed_unreleased_cleanup_pending", func(t *testing.T) {
		if err := commitLeaseCase(ctx, pool, "failed", false, true); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("invalid_failed_unreleased_cleanup_pending_false", func(t *testing.T) {
		err := commitLeaseCase(ctx, pool, "failed", false, false)
		assertCheck(t, err, "unreleased lease on a failed workspace requires cleanup_pending")
	})
	t.Run("released_after_cleanup", func(t *testing.T) {
		if err := commitLeaseCase(ctx, pool, "failed", true, false); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("workspace_update_cannot_bypass", func(t *testing.T) {
		err := withTx(ctx, pool, func(tx pgx.Tx) error {
			if err := insertBase(ctx, tx, "provisioning", 1); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO selene.cache_leases (id, repository_id, workspace_id, cleanup_pending)
				VALUES ('m1_lease', 'm1_repo', 'm1_ws', false)`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE selene.workspaces SET status = 'failed' WHERE id = 'm1_ws'`)
			return err
		})
		assertCheck(t, err, "unreleased lease on a failed workspace requires cleanup_pending")
	})
	t.Run("lease_update_cannot_bypass", func(t *testing.T) {
		err := withTx(ctx, pool, func(tx pgx.Tx) error {
			if err := insertBase(ctx, tx, "failed", 1); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO selene.cache_leases (id, repository_id, workspace_id, cleanup_pending)
				VALUES ('m1_lease', 'm1_repo', 'm1_ws', true)`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE selene.cache_leases SET cleanup_pending = false WHERE id = 'm1_lease'`)
			return err
		})
		assertCheck(t, err, "unreleased lease on a failed workspace requires cleanup_pending")
	})
	t.Run("same_transaction_may_set_both_before_commit", func(t *testing.T) {
		err := withTx(ctx, pool, func(tx pgx.Tx) error {
			if err := insertBase(ctx, tx, "provisioning", 1); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO selene.cache_leases (id, repository_id, workspace_id, cleanup_pending)
				VALUES ('m1_lease', 'm1_repo', 'm1_ws', false)`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE selene.workspaces SET status = 'failed' WHERE id = 'm1_ws'`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE selene.cache_leases SET cleanup_pending = true WHERE id = 'm1_lease'`)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := clearFixtureErr(ctx, pool); err != nil {
			t.Fatal(err)
		}
	})
}

func TestOperationEventsAppendOnly(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if err := MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	err := withTx(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO selene.operation_events (id, correlation_id, event_type)
			VALUES ('m1_event', 'm1-correlation', 'repository_registered')`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM selene.operation_events WHERE id = 'm1_event'`)
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55000" {
		t.Fatalf("err = %v", err)
	}
}

func testPool(t *testing.T) *pgxpool.Pool {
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
	pool, err := OpenPool(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func assertColumnsAbsent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, view, column string) {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = 'selene' AND table_name = $1 AND column_name = $2`, view, column).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%s.%s is visible", view, column)
	}
}

func commitLeaseCase(ctx context.Context, pool *pgxpool.Pool, status string, released bool, cleanup bool) error {
	leaseCount := 0
	if !released {
		leaseCount = 1
	}
	err := withTx(ctx, pool, func(tx pgx.Tx) error {
		if err := insertBase(ctx, tx, status, leaseCount); err != nil {
			return err
		}
		var releasedAt any
		if released {
			releasedAt = time.Now().UTC()
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO selene.cache_leases (id, repository_id, workspace_id, released_at, cleanup_pending)
			VALUES ('m1_lease', 'm1_repo', 'm1_ws', $1, $2)`, releasedAt, cleanup)
		return err
	})
	if err == nil {
		_ = clearFixtureErr(ctx, pool)
	}
	return err
}

func insertBase(ctx context.Context, tx pgx.Tx, status string, leaseCount int) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.repositories (
			id, name, remote_url, provider, default_branch, status, cache_path
		) VALUES (
			'm1_repo', 'm1', 'https://example.com/m1.git', 'other', 'main', 'registered', 'repos/m1_repo.git'
		)`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.cache_entries (repository_id, state, lease_count)
		VALUES ('m1_repo', 'empty', $1)`, leaseCount); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO selene.workspaces (
			id, name, repository_id, base_commit, path, status, node_id
		) VALUES (
			'm1_ws', 'm1', 'm1_repo', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'workspaces/m1_ws', $1, 'node-a'
		)`, status)
	return err
}

func withTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func clearFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	if err := clearFixtureErr(ctx, pool); err != nil {
		t.Fatal(err)
	}
}

func clearFixtureErr(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	statements := []string{
		`DELETE FROM selene.operation_events WHERE id = 'm1_event'`,
		`DELETE FROM selene.cache_leases WHERE repository_id = 'm1_repo'`,
		`UPDATE selene.cache_entries SET lease_count = 0 WHERE repository_id = 'm1_repo'`,
		`DELETE FROM selene.workspaces WHERE id = 'm1_ws'`,
		`DELETE FROM selene.cache_entries WHERE repository_id = 'm1_repo'`,
		`DELETE FROM selene.repositories WHERE id = 'm1_repo'`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func assertCheck(t *testing.T, err error, message string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.Message != message {
		t.Fatalf("err = %v", err)
	}
}
