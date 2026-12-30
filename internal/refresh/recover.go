package refresh

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Recover marks interrupted refreshes failed and removes stale keep files.
// It does not delete pack objects or move a pin.
func (s *Service) Recover(ctx context.Context) error {
	if s == nil || s.Pool == nil {
		return nil
	}
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `
		SELECT o.id, o.repository_id, r.cache_path, r.cached_commit IS NOT NULL, r.status
		FROM selene.operations o
		JOIN selene.repositories r ON r.id = o.repository_id
		WHERE o.type = 'repository_sync'
		  AND o.status IN ('accepted', 'running', 'needs_reconciliation')`)
	if err != nil {
		return err
	}
	type item struct {
		opID, repoID, path, status string
		hadPin                     bool
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.opID, &it.repoID, &it.path, &it.hadPin, &it.status); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, it := range items {
		if _, err := conn.Exec(ctx, `
			UPDATE selene.operations
			SET status = 'needs_reconciliation', error_code = $2, error_message = $2
			WHERE id = $1 AND status IN ('accepted', 'running')`, it.opID, Interrupted); err != nil {
			return err
		}
		if it.status == "syncing" {
			next := "error"
			if it.hadPin {
				next = "degraded"
			}
			if _, err := conn.Exec(ctx, `UPDATE selene.repositories SET status = $2, updated_at = now() WHERE id = $1 AND status = 'syncing'`, it.repoID, next); err != nil {
				return err
			}
			if _, err := conn.Exec(ctx, `UPDATE selene.cache_entries SET state = $2, last_error_code = $3 WHERE repository_id = $1 AND state = 'warming'`, it.repoID, next, Interrupted); err != nil {
				return err
			}
		}
		cleanMirror(s.DataDir, it.repoID, it.path, it.opID)
		if _, err := conn.Exec(ctx, `
			UPDATE selene.operations
			SET status = 'failed', error_code = $2, error_message = $2, finished_at = now()
			WHERE id = $1 AND status = 'needs_reconciliation'`, it.opID, Interrupted); err != nil {
			return err
		}
	}
	return nil
}

func cleanMirror(dataDir, id, cachePath, opID string) {
	path, err := mirrorPath(dataDir, id)
	if err != nil {
		return
	}
	if cachePath != "" && filepath.Clean(cachePath) != filepath.Clean(path) {
		return
	}
	removeKeep(path, opID)
	removeTmpPacks(path)
}

func removeKeep(root, opID string) {
	dir := filepath.Join(root, "objects", "pack")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	want := "selene-sync-" + opID + "\n"
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".keep") {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		body, err := os.ReadFile(full)
		if err != nil || string(body) != want {
			continue
		}
		_ = os.Remove(full)
	}
}

func removeTmpPacks(root string) {
	dir := filepath.Join(root, "objects", "pack")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "tmp_pack_") {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}
