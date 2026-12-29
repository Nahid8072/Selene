package refresh

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errMissing = errors.New("missing")

type repoRow struct {
	URL           string
	DefaultBranch string
	Status        string
	Cached        *string
}

func tryLock(ctx context.Context, conn *pgxpool.Conn, id string) (bool, error) {
	var ok bool
	err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1, hashtext($2))", lockClass, id).Scan(&ok)
	return ok, err
}

func unlock(ctx context.Context, conn *pgxpool.Conn, id string) {
	_, _ = conn.Exec(ctx, "SELECT pg_advisory_unlock($1, hashtext($2))", lockClass, id)
}

func inflight(ctx context.Context, conn *pgxpool.Conn, id string) (string, string, bool, error) {
	var opID, status string
	err := conn.QueryRow(ctx, `
		SELECT id, status FROM selene.operations
		WHERE type = 'repository_sync' AND repository_id = $1
		  AND status IN ('accepted', 'running', 'needs_reconciliation')
		ORDER BY started_at DESC NULLS LAST
		LIMIT 1`, id).Scan(&opID, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if status == "needs_reconciliation" {
		return "", "", true, nil
	}
	return opID, status, false, nil
}

func loadRepo(ctx context.Context, conn *pgxpool.Conn, id string) (repoRow, error) {
	var row repoRow
	err := conn.QueryRow(ctx, `
		SELECT remote_url, default_branch, status, cached_commit
		FROM selene.repositories WHERE id = $1`, id).Scan(&row.URL, &row.DefaultBranch, &row.Status, &row.Cached)
	if errors.Is(err, pgx.ErrNoRows) {
		return repoRow{}, errMissing
	}
	return row, err
}

func startTx(ctx context.Context, conn *pgxpool.Conn, opID, eventID, repoID, correlation string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE selene.repositories SET status = 'syncing', updated_at = now() WHERE id = $1`, repoID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE selene.cache_entries SET state = 'warming' WHERE repository_id = $1`, repoID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.operations (id, type, status, repository_id, correlation_id, started_at)
		VALUES ($1, 'repository_sync', 'running', $2, $3, now())`, opID, repoID, correlation); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.operation_events (id, correlation_id, repository_id, event_type, attributes)
		VALUES ($1, $2, $3, 'cache_warm_started', '{}')`, eventID, correlation, repoID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type measured struct {
	format   string
	pin      string
	count    *int64
	countSrc string
	disk     *int64
	diskSrc  string
}

func successTx(ctx context.Context, conn *pgxpool.Conn, job job, m measured) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE selene.repositories
		SET status = 'ready', cached_commit = $2, last_synced_at = $3, updated_at = $3
		WHERE id = $1`, job.repoID, m.pin, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.cache_entries
		SET state = 'ready', object_format = $2,
		    object_count = $3, object_count_source = $4,
		    disk_bytes = $5, disk_bytes_source = $6,
		    last_successful_sync_at = $7, last_error_code = NULL
		WHERE repository_id = $1`, job.repoID, m.format, m.count, m.countSrc, m.disk, m.diskSrc, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.operations
		SET status = 'succeeded', finished_at = $2
		WHERE id = $1`, job.opID, now); err != nil {
		return err
	}
	eventID, err := newUUID()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.operation_events (id, correlation_id, repository_id, event_type, attributes)
		VALUES ($1, $2, $3, 'cache_warm_completed', '{}')`, eventID, job.correlation, job.repoID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func failureTx(ctx context.Context, conn *pgxpool.Conn, job job, code string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	status := "error"
	if job.hadPin {
		status = "degraded"
	}
	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE selene.repositories SET status = $2, updated_at = $3 WHERE id = $1`, job.repoID, status, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.cache_entries SET state = $2, last_error_code = $3 WHERE repository_id = $1`, job.repoID, status, code); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.operations
		SET status = 'failed', error_code = $2, error_message = $2, finished_at = $3
		WHERE id = $1`, job.opID, code, now); err != nil {
		return err
	}
	eventID, err := newUUID()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.operation_events (id, correlation_id, repository_id, event_type, attributes)
		VALUES ($1, $2, $3, 'cache_warm_failed', '{}')`, eventID, job.correlation, job.repoID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
