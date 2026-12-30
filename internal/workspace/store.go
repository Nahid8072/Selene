package workspace

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

type repoRow struct {
	status string
	cached *string
	format *string
}

func loadRepo(ctx context.Context, tx pgx.Tx, id string) (repoRow, error) {
	var row repoRow
	err := tx.QueryRow(ctx, `
		SELECT r.status, r.cached_commit, c.object_format
		FROM selene.repositories r
		JOIN selene.cache_entries c ON c.repository_id = r.id
		WHERE r.id = $1`, id).Scan(&row.status, &row.cached, &row.format)
	return row, err
}

func startProvision(ctx context.Context, tx pgx.Tx, wsID, leaseID, opID, eventA, eventB, eventC, repoID, name, sha string, label *string, correlation string) error {
	if err := lockCache(ctx, tx, repoID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.workspaces
			(id, name, repository_id, base_commit, path, status, agent_label, node_id)
		VALUES ($1, $2, $3, $4, $5, 'provisioning', $6, 'node-a')`,
		wsID, name, repoID, sha, "workspaces/"+wsID, label); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.cache_leases (id, repository_id, workspace_id, cleanup_pending)
		VALUES ($1, $2, $3, false)`, leaseID, repoID, wsID); err != nil {
		return err
	}
	if err := recomputeLeases(ctx, tx, repoID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.operations
			(id, type, status, repository_id, workspace_id, correlation_id, started_at)
		VALUES ($1, 'workspace_provision', 'running', $2, $3, $4, now())`,
		opID, repoID, wsID, correlation); err != nil {
		return err
	}
	return insertEvents(ctx, tx, []eventSpec{
		{eventA, correlation, repoID, wsID, "workspace_requested"},
		{eventB, correlation, repoID, wsID, "cache_lease_acquired"},
		{eventC, correlation, repoID, wsID, "workspace_provision_started"},
	})
}

func finishProvision(ctx context.Context, tx pgx.Tx, wsID, opID, eventID, correlation, repoID string) error {
	tag, err := tx.Exec(ctx, `
		UPDATE selene.workspaces
		SET status = 'ready', ready_at = now(), error_code = NULL, error_message = NULL
		WHERE id = $1 AND status = 'provisioning'`, wsID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errNotPersisted
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.operations
		SET status = 'succeeded', finished_at = now(), error_code = NULL, error_message = NULL
		WHERE id = $1 AND status = 'running'`, opID); err != nil {
		return err
	}
	return insertEvents(ctx, tx, []eventSpec{{eventID, correlation, repoID, wsID, "workspace_provision_completed"}})
}

func failProvision(ctx context.Context, tx pgx.Tx, wsID, opID, eventID, repoID, correlation, code string, release bool) error {
	if err := lockCache(ctx, tx, repoID); err != nil {
		return err
	}
	if release {
		if _, err := tx.Exec(ctx, `
			UPDATE selene.cache_leases
			SET released_at = now(), cleanup_pending = false
			WHERE workspace_id = $1 AND released_at IS NULL`, wsID); err != nil {
			return err
		}
		if err := recomputeLeases(ctx, tx, repoID); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE selene.cache_leases
			SET cleanup_pending = true
			WHERE workspace_id = $1 AND released_at IS NULL`, wsID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.workspaces
		SET status = 'failed', error_code = $2, error_message = $2
		WHERE id = $1 AND status = 'provisioning'`, wsID, code); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.operations
		SET status = 'failed', finished_at = now(), error_code = $2, error_message = $2
		WHERE id = $1 AND status IN ('running', 'needs_reconciliation')`, opID, code); err != nil {
		return err
	}
	events := []eventSpec{{eventID, correlation, repoID, wsID, "workspace_provision_failed"}}
	if release {
		released, err := newUUID()
		if err != nil {
			return err
		}
		events = append(events, eventSpec{released, correlation, repoID, wsID, "cache_lease_released"})
	}
	return insertEvents(ctx, tx, events)
}

func beginDestroy(ctx context.Context, tx pgx.Tx, wsID, opID, correlation string) error {
	tag, err := tx.Exec(ctx, `
		UPDATE selene.workspaces SET status = 'destroying'
		WHERE id = $1 AND status = 'ready'`, wsID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errNotPersisted
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.cache_leases SET cleanup_pending = true
		WHERE workspace_id = $1 AND released_at IS NULL`, wsID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO selene.operations
			(id, type, status, repository_id, workspace_id, correlation_id, started_at)
		SELECT $1, 'workspace_destroy', 'running', repository_id, id, $2, now()
		FROM selene.workspaces WHERE id = $3`, opID, correlation, wsID)
	return err
}

func finishDestroy(ctx context.Context, tx pgx.Tx, wsID, opID, correlation, repoID string, opFailed bool) error {
	if err := lockCache(ctx, tx, repoID); err != nil {
		return err
	}
	var unreleased int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM selene.cache_leases
		WHERE workspace_id = $1 AND released_at IS NULL`, wsID).Scan(&unreleased); err != nil {
		return err
	}
	if unreleased > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE selene.cache_leases
			SET released_at = now(), cleanup_pending = false
			WHERE workspace_id = $1 AND released_at IS NULL`, wsID); err != nil {
			return err
		}
		if err := recomputeLeases(ctx, tx, repoID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.workspaces
		SET status = 'destroyed', destroyed_at = COALESCE(destroyed_at, now())
		WHERE id = $1 AND status IN ('destroying', 'failed', 'ready')`, wsID); err != nil {
		return err
	}
	status := "succeeded"
	if opFailed {
		status = "failed"
	}
	if opFailed {
		if _, err := tx.Exec(ctx, `
			UPDATE selene.operations
			SET status = 'failed', finished_at = now(), error_code = $2, error_message = $2
			WHERE id = $1`, opID, Interrupted); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE selene.operations
			SET status = $2, finished_at = now()
			WHERE id = $1`, opID, status); err != nil {
			return err
		}
	}
	destroyedEvent, err := newUUID()
	if err != nil {
		return err
	}
	events := []eventSpec{{destroyedEvent, correlation, repoID, wsID, "workspace_destroyed"}}
	if unreleased > 0 {
		released, err := newUUID()
		if err != nil {
			return err
		}
		events = append(events, eventSpec{released, correlation, repoID, wsID, "cache_lease_released"})
	}
	return insertEvents(ctx, tx, events)
}

func lockCache(ctx context.Context, tx pgx.Tx, repoID string) error {
	var n int
	return tx.QueryRow(ctx, `SELECT lease_count FROM selene.cache_entries WHERE repository_id = $1 FOR UPDATE`, repoID).Scan(&n)
}

func recomputeLeases(ctx context.Context, tx pgx.Tx, repoID string) error {
	_, err := tx.Exec(ctx, `
		UPDATE selene.cache_entries
		SET lease_count = (
			SELECT count(*) FROM selene.cache_leases
			WHERE repository_id = $1 AND released_at IS NULL
		)
		WHERE repository_id = $1`, repoID)
	return err
}

type eventSpec struct {
	id, correlation, repoID, wsID, kind string
}

func insertEvents(ctx context.Context, tx pgx.Tx, events []eventSpec) error {
	for _, event := range events {
		if _, err := tx.Exec(ctx, `
			INSERT INTO selene.operation_events
				(id, correlation_id, repository_id, workspace_id, event_type)
			VALUES ($1, $2, $3, $4, $5)`,
			event.id, event.correlation, event.repoID, event.wsID, event.kind); err != nil {
			return err
		}
	}
	return nil
}

var errNotPersisted = errors.New("not persisted")

func insertDestroyTx(ctx context.Context, tx pgx.Tx, opID, wsID, repoID, correlation, status string) error {
	if status == "succeeded" {
		_, err := tx.Exec(ctx, `
			INSERT INTO selene.operations
				(id, type, status, repository_id, workspace_id, correlation_id, started_at, finished_at)
			VALUES ($1, 'workspace_destroy', 'succeeded', $2, $3, $4, now(), now())`,
			opID, repoID, wsID, correlation)
		return err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO selene.operations
			(id, type, status, repository_id, workspace_id, correlation_id, started_at)
		VALUES ($1, 'workspace_destroy', 'running', $2, $3, $4, now())`,
		opID, repoID, wsID, correlation)
	return err
}

func failOpenDestroy(ctx context.Context, tx pgx.Tx, wsID, opID string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE selene.cache_leases SET cleanup_pending = true
		WHERE workspace_id = $1 AND released_at IS NULL`, wsID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		UPDATE selene.operations
		SET status = 'failed', finished_at = now(), error_code = $2, error_message = $2
		WHERE id = $1 AND status = 'running'`, opID, PathRejected)
	return err
}
