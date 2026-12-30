package workspace

import (
	"context"
)

// Recover closes interrupted provision and destroy operations before the listener starts.
// A recovered operation is failed with interrupted. It is not marked succeeded.
func (s *Service) Recover(ctx context.Context) error {
	if s == nil || s.Pool == nil {
		return nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, type, repository_id, workspace_id, correlation_id
		FROM selene.operations
		WHERE type IN ('workspace_provision', 'workspace_destroy')
		  AND status IN ('accepted', 'running', 'needs_reconciliation')`)
	if err != nil {
		return err
	}
	type item struct{ id, typ, repo, ws, correlation string }
	var pending []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.typ, &it.repo, &it.ws, &it.correlation); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, it := range pending {
		if err := s.recoverOne(ctx, it.id, it.typ, it.repo, it.ws, it.correlation); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) recoverOne(ctx context.Context, opID, typ, repo, ws, correlation string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		UPDATE selene.operations
		SET status = 'needs_reconciliation', error_code = $2, error_message = $2
		WHERE id = $1 AND status IN ('accepted', 'running', 'needs_reconciliation')`,
		opID, NeedsReconciliation); err != nil {
		return err
	}
	absent := false
	if s.DataDir != "" {
		var absentErr error
		absent, absentErr = workspaceAbsent(s.DataDir, ws)
		if absentErr != nil {
			absent = false
		}
	}
	if typ == "workspace_provision" {
		if absent {
			if err := removeWorkspaceDir(s.DataDir, ws); err == nil {
				again, againErr := workspaceAbsent(s.DataDir, ws)
				absent = againErr == nil && again
			}
		}
		if absent {
			if err := failProvision(ctx, tx, ws, opID, mustID(), repo, correlation, Interrupted, true); err != nil {
				return err
			}
		} else if err := failProvision(ctx, tx, ws, opID, mustID(), repo, correlation, NeedsReconciliation, false); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if absent {
		if err := finishDestroy(ctx, tx, ws, opID, correlation, repo, true); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if err := removeWorkspaceDir(s.DataDir, ws); err == nil {
		again, againErr := workspaceAbsent(s.DataDir, ws)
		if againErr == nil && again {
			if err := finishDestroy(ctx, tx, ws, opID, correlation, repo, true); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.cache_leases SET cleanup_pending = true
		WHERE workspace_id = $1 AND released_at IS NULL`, ws); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE selene.operations
		SET status = 'failed', finished_at = now(), error_code = $2, error_message = $2
		WHERE id = $1`, opID, Interrupted); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func mustID() string {
	id, err := newUUID()
	if err != nil {
		return "recovery-event"
	}
	return id
}
