package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"selene/internal/dblock"
	"selene/internal/gittransport"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	Pool    *pgxpool.Pool
	DataDir string
	Root    context.Context
}

var (
	removeMu         sync.Mutex
	removeWorkspace  = removeWorkspaceDir
	checkoutMu       sync.Mutex
	checkoutOverride string
)

type Accepted struct {
	OperationID string
	WorkspaceID string
	Status      string
}

func (s *Service) Create(ctx context.Context, correlation string, body []byte) (Accepted, *Error) {
	req, apiErr := parseBody(body)
	if apiErr != nil {
		return Accepted{}, apiErr
	}
	if s == nil || s.Pool == nil {
		return Accepted{}, fail(NotPersisted, 500)
	}
	if s.DataDir == "" {
		return Accepted{}, fail(StoragePathUnavailable, 500)
	}
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return Accepted{}, fail(NotPersisted, 500)
	}
	handed := false
	shared := false
	workspaceHeld := false
	wsID := ""
	defer func() {
		if handed {
			return
		}
		if workspaceHeld {
			_ = dblock.UnlockExclusive(context.Background(), conn, dblock.WorkspaceClass, wsID)
		}
		if shared {
			_ = dblock.UnlockShared(context.Background(), conn, dblock.CheckoutClass, req.repositoryID)
		}
		dblock.Release(conn)
	}()
	if err := dblock.LockShared(ctx, conn, dblock.CheckoutClass, req.repositoryID); err != nil {
		if ctx.Err() != nil {
			return Accepted{}, fail(GitTimeout, 500)
		}
		return Accepted{}, fail(NotPersisted, 500)
	}
	shared = true
	row, apiErr := s.readyCommit(ctx, conn, req)
	if apiErr != nil {
		return Accepted{}, apiErr
	}
	mirror, err := mirrorGitDir(s.DataDir, req.repositoryID)
	if err != nil {
		return Accepted{}, fail(CacheNotReady, 409)
	}
	format := ""
	if row.format != nil {
		format = *row.format
	}
	if format == "" {
		format, err = gitDirOutput(ctx, mirror, "rev-parse", "--show-object-format")
		if err != nil || (format != "sha1" && format != "sha256") {
			return Accepted{}, fail(CacheNotReady, 409)
		}
	}
	if !widthMatches(format, req.commitSHA) {
		return Accepted{}, fail(InvalidCommitSHA, 400)
	}
	kind, err := gitDirOutput(ctx, mirror, "cat-file", "-t", req.commitSHA)
	if err != nil || kind != "commit" {
		return Accepted{}, fail(CacheNotReady, 409)
	}
	ids, err := newIDs(6)
	if err != nil {
		return Accepted{}, fail(NotPersisted, 500)
	}
	wsID = ids[0]
	if err := dblock.LockExclusive(ctx, conn, dblock.WorkspaceClass, wsID); err != nil {
		if ctx.Err() != nil {
			return Accepted{}, fail(GitTimeout, 500)
		}
		return Accepted{}, fail(NotPersisted, 500)
	}
	workspaceHeld = true
	tx, err := conn.Begin(ctx)
	if err != nil {
		return Accepted{}, fail(NotPersisted, 500)
	}
	err = startProvision(ctx, tx, ids[0], ids[1], ids[2], ids[3], ids[4], ids[5], req.repositoryID, req.name, req.commitSHA, req.agentLabel, correlation)
	if err != nil {
		_ = tx.Rollback(ctx)
		return Accepted{}, fail(NotPersisted, 500)
	}
	if err := tx.Commit(ctx); err != nil {
		return Accepted{}, fail(NotPersisted, 500)
	}
	root := s.Root
	if root == nil {
		root = context.Background()
	}
	go s.provision(root, conn, provisionJob{
		wsID: ids[0], opID: ids[2], repoID: req.repositoryID, correlation: correlation,
		sha: req.commitSHA, format: format, mirror: mirror,
	})
	handed = true
	return Accepted{OperationID: ids[2], WorkspaceID: ids[0], Status: "running"}, nil
}

type provisionJob struct {
	wsID, opID, repoID, correlation, sha, format, mirror string
}

func (s *Service) provision(root context.Context, conn *pgxpool.Conn, job provisionJob) {
	shared := true
	held := true
	defer func() {
		if shared {
			_ = dblock.UnlockShared(context.Background(), conn, dblock.CheckoutClass, job.repoID)
		}
		if held {
			_ = dblock.UnlockExclusive(context.Background(), conn, dblock.WorkspaceClass, job.wsID)
		}
		dblock.Release(conn)
	}()
	ctx, cancel := context.WithTimeout(root, gittransport.NetworkPhaseLimit)
	defer cancel()
	code := s.checkout(ctx, job)
	if err := dblock.UnlockShared(context.Background(), conn, dblock.CheckoutClass, job.repoID); err != nil {
		shared = true
	} else {
		shared = false
	}
	if code == "" {
		s.succeed(conn, job)
		return
	}
	s.fail(conn, job, code)
}

func (s *Service) checkout(ctx context.Context, job provisionJob) string {
	checkoutMu.Lock()
	override := checkoutOverride
	checkoutMu.Unlock()
	if err := createWorkspaceDir(s.DataDir, job.wsID); err != nil {
		return PathRejected
	}
	if override != "" {
		return override
	}
	workspace := filepath.Join(s.DataDir, "workspaces", job.wsID)
	objects := filepath.Join(job.mirror, "objects")
	err := provisionGit(ctx, s.DataDir, job.wsID, workspace, objects, job.format, job.sha)
	if err == nil {
		return ""
	}
	if ctx.Err() != nil {
		return GitTimeout
	}
	if errors.Is(err, errHead) {
		return HeadMismatch
	}
	return PathRejected
}

func (s *Service) succeed(conn *pgxpool.Conn, job provisionJob) {
	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return
	}
	eventID, err := newUUID()
	if err != nil {
		_ = tx.Rollback(ctx)
		return
	}
	if err := finishProvision(ctx, tx, job.wsID, job.opID, eventID, job.correlation, job.repoID); err != nil {
		_ = tx.Rollback(ctx)
		s.fail(conn, job, NotPersisted)
		return
	}
	_ = tx.Commit(ctx)
}

func (s *Service) fail(conn *pgxpool.Conn, job provisionJob, code string) {
	ctx := context.Background()
	release := false
	removeMu.Lock()
	rm := removeWorkspace
	removeMu.Unlock()
	if err := rm(s.DataDir, job.wsID); err == nil {
		absent, absentErr := workspaceAbsent(s.DataDir, job.wsID)
		release = absentErr == nil && absent
	}
	if !release {
		code = PathRejected
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return
	}
	eventID, err := newUUID()
	if err != nil {
		_ = tx.Rollback(ctx)
		return
	}
	if err := failProvision(ctx, tx, job.wsID, job.opID, eventID, job.repoID, job.correlation, code, release); err != nil {
		_ = tx.Rollback(ctx)
		return
	}
	_ = tx.Commit(ctx)
}

func (s *Service) readyCommit(ctx context.Context, conn *pgxpool.Conn, req request) (repoRow, *Error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return repoRow{}, fail(NotPersisted, 500)
	}
	defer tx.Rollback(ctx)
	row, err := loadRepo(ctx, tx, req.repositoryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return repoRow{}, fail(NotFound, 404)
	}
	if err != nil {
		return repoRow{}, fail(NotPersisted, 500)
	}
	if row.status == "syncing" {
		return repoRow{}, fail(SyncInProgress, 409)
	}
	if row.cached == nil || (row.status != "ready" && row.status != "degraded") {
		return repoRow{}, fail(CacheNotReady, 409)
	}
	return row, nil
}

func widthMatches(format, sha string) bool {
	switch format {
	case "sha1":
		return len(sha) == 40
	case "sha256":
		return len(sha) == 64
	default:
		return false
	}
}

func mirrorGitDir(dataDir, repoID string) (string, error) {
	if !validID(repoID) {
		return "", errBadName
	}
	root, err := openTrustedDir(dataDir)
	if err != nil {
		return "", err
	}
	defer closeFD(root)
	repos, err := openExistingDir(root, "repos")
	if err != nil {
		return "", err
	}
	defer closeFD(repos)
	name := repoID + ".git"
	fd, err := openExistingDir(repos, name)
	if err != nil {
		return "", err
	}
	closeFD(fd)
	return filepath.Join(dataDir, "repos", name), nil
}

func newIDs(n int) ([]string, error) {
	ids := make([]string, n)
	for i := range ids {
		id, err := newUUID()
		if err != nil {
			return nil, err
		}
		ids[i] = id
	}
	return ids, nil
}

func (s *Service) GetOperation(ctx context.Context, id, correlation string) (map[string]any, *Error) {
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	if !validID(id) {
		return nil, fail(NotFound, 404)
	}
	var typ, status, corr string
	var repo, ws, code, message *string
	var started, finished *time.Time
	err := s.Pool.QueryRow(ctx, `
		SELECT type, status, repository_id, workspace_id, correlation_id, error_code, error_message, started_at, finished_at
		FROM selene.operations WHERE id = $1`, id).Scan(&typ, &status, &repo, &ws, &corr, &code, &message, &started, &finished)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fail(NotFound, 404)
	}
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	body := map[string]any{
		"id": id, "type": typ, "status": status, "correlation_id": correlation,
		"repository_id": repo, "workspace_id": ws, "error_code": code, "error_message": message,
	}
	return body, nil
}

func (s *Service) Get(ctx context.Context, id, correlation string) (map[string]any, *Error) {
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	if !validID(id) {
		return nil, fail(NotFound, 404)
	}
	return s.scanWorkspace(ctx, id, correlation)
}

func (s *Service) scanWorkspace(ctx context.Context, id, correlation string) (map[string]any, *Error) {
	var name, repo, base, status, node string
	var branch, label, code, message *string
	var created time.Time
	var ready, destroyed *time.Time
	err := s.Pool.QueryRow(ctx, `
		SELECT id, name, repository_id, base_commit, branch_name, status, agent_label, node_id,
		       created_at, ready_at, destroyed_at, error_code, error_message
		FROM selene.workspaces_public WHERE id = $1`, id).Scan(
		new(string), &name, &repo, &base, &branch, &status, &label, &node,
		&created, &ready, &destroyed, &code, &message)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fail(NotFound, 404)
	}
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	var lease *string
	_ = s.Pool.QueryRow(ctx, `
		SELECT id FROM selene.cache_leases
		WHERE workspace_id = $1 AND released_at IS NULL`, id).Scan(&lease)
	var head *string
	if absent, absentErr := workspaceAbsent(s.DataDir, id); absentErr == nil && !absent && s.DataDir != "" {
		home, homeErr := os.MkdirTemp("", "selene-ws-read-")
		if homeErr == nil {
			defer os.RemoveAll(home)
			hooks := filepath.Join(s.DataDir, "workspaces", id, ".git", "selene-hooks")
			if value, gitErr := gitOutput(ctx, filepath.Join(s.DataDir, "workspaces", id), hooks, home, "rev-parse", "HEAD"); gitErr == nil && fullSHA(value) {
				head = &value
			}
		}
	}
	return map[string]any{
		"id": id, "name": name, "repository_id": repo, "base_commit": base, "branch_name": branch,
		"status": status, "agent_label": label, "node_id": node, "created_at": created,
		"ready_at": ready, "destroyed_at": destroyed, "error_code": code, "error_message": message,
		"cache_lease_id": lease, "head_sha": head, "changed_path_count": nil, "uncommitted_path_count": nil,
		"freshness": "unavailable", "correlation_id": correlation,
	}, nil
}

func (s *Service) List(ctx context.Context, correlation, repoFilter, pageRaw, sizeRaw string) (map[string]any, *Error) {
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	page := 1
	size := 20
	if pageRaw != "" {
		n, err := strconv.Atoi(pageRaw)
		if err != nil || n < 1 {
			return nil, fail(PageOutOfRange, 400)
		}
		page = n
	}
	if sizeRaw != "" {
		n, err := strconv.Atoi(sizeRaw)
		if err != nil || n < 1 || n > 100 {
			return nil, fail(PageOutOfRange, 400)
		}
		size = n
	}
	if repoFilter != "" && !validID(repoFilter) {
		return nil, fail(InvalidRequestBody, 400)
	}
	var total int
	var err error
	if repoFilter == "" {
		err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM selene.workspaces_public`).Scan(&total)
	} else {
		err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM selene.workspaces_public WHERE repository_id = $1`, repoFilter).Scan(&total)
	}
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	offset := (page - 1) * size
	if offset > total && total > 0 {
		return nil, fail(PageOutOfRange, 400)
	}
	var rows pgx.Rows
	if repoFilter == "" {
		rows, err = s.Pool.Query(ctx, `
			SELECT id FROM selene.workspaces_public
			ORDER BY created_at, id LIMIT $1 OFFSET $2`, size, offset)
	} else {
		rows, err = s.Pool.Query(ctx, `
			SELECT id FROM selene.workspaces_public
			WHERE repository_id = $1
			ORDER BY created_at, id LIMIT $2 OFFSET $3`, repoFilter, size, offset)
	}
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	defer rows.Close()
	data := []any{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fail(NotPersisted, 500)
		}
		item, apiErr := s.scanWorkspace(ctx, id, correlation)
		if apiErr != nil {
			return nil, apiErr
		}
		data = append(data, item)
	}
	return map[string]any{
		"page": page, "page_size": size, "total": total, "data": data, "correlation_id": correlation,
	}, nil
}

func (s *Service) Destroy(ctx context.Context, id, correlation string) (Accepted, *Error) {
	if s == nil || s.Pool == nil {
		return Accepted{}, fail(NotPersisted, 500)
	}
	if s.DataDir == "" {
		return Accepted{}, fail(StoragePathUnavailable, 500)
	}
	if !validID(id) {
		return Accepted{}, fail(NotFound, 404)
	}
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return Accepted{}, fail(NotPersisted, 500)
	}
	handed := false
	held := false
	defer func() {
		if handed {
			return
		}
		if held {
			_ = dblock.UnlockExclusive(context.Background(), conn, dblock.WorkspaceClass, id)
		}
		dblock.Release(conn)
	}()
	if err := dblock.LockExclusive(ctx, conn, dblock.WorkspaceClass, id); err != nil {
		if ctx.Err() != nil {
			return Accepted{}, fail(GitTimeout, 500)
		}
		return Accepted{}, fail(NotPersisted, 500)
	}
	held = true
	var status, repo string
	err = conn.QueryRow(ctx, `SELECT status, repository_id FROM selene.workspaces WHERE id = $1`, id).Scan(&status, &repo)
	if errors.Is(err, pgx.ErrNoRows) {
		return Accepted{}, fail(NotFound, 404)
	}
	if err != nil {
		return Accepted{}, fail(NotPersisted, 500)
	}
	opID, err := newUUID()
	if err != nil {
		return Accepted{}, fail(NotPersisted, 500)
	}
	switch status {
	case "destroyed":
		if err := s.insertDestroy(ctx, conn, opID, id, repo, correlation, "succeeded"); err != nil {
			return Accepted{}, fail(NotPersisted, 500)
		}
		return Accepted{OperationID: opID, WorkspaceID: id, Status: "succeeded"}, nil
	case "ready", "destroying", "failed":
		tx, err := conn.Begin(ctx)
		if err != nil {
			return Accepted{}, fail(NotPersisted, 500)
		}
		if status == "ready" {
			if err := beginDestroy(ctx, tx, id, opID, correlation); err != nil {
				_ = tx.Rollback(ctx)
				return Accepted{}, fail(NotPersisted, 500)
			}
		} else if err := insertDestroyTx(ctx, tx, opID, id, repo, correlation, "running"); err != nil {
			_ = tx.Rollback(ctx)
			return Accepted{}, fail(NotPersisted, 500)
		}
		if err := tx.Commit(ctx); err != nil {
			return Accepted{}, fail(NotPersisted, 500)
		}
		root := s.Root
		if root == nil {
			root = context.Background()
		}
		go s.destroy(root, conn, id, opID, repo, correlation)
		handed = true
		return Accepted{OperationID: opID, WorkspaceID: id, Status: "running"}, nil
	default:
		return Accepted{}, fail(LeaseHeld, 409)
	}
}

func (s *Service) destroy(root context.Context, conn *pgxpool.Conn, id, opID, repo, correlation string) {
	defer func() {
		_ = dblock.UnlockExclusive(context.Background(), conn, dblock.WorkspaceClass, id)
		dblock.Release(conn)
	}()
	ctx, cancel := context.WithTimeout(root, gittransport.NetworkPhaseLimit)
	defer cancel()
	_ = ctx
	removed := false
	if err := removeWorkspaceDir(s.DataDir, id); err == nil {
		absent, absentErr := workspaceAbsent(s.DataDir, id)
		removed = absentErr == nil && absent
	}
	tx, err := conn.Begin(context.Background())
	if err != nil {
		return
	}
	if removed {
		if err := finishDestroy(context.Background(), tx, id, opID, correlation, repo, false); err != nil {
			_ = tx.Rollback(context.Background())
			return
		}
	} else if err := failOpenDestroy(context.Background(), tx, id, opID); err != nil {
		_ = tx.Rollback(context.Background())
		return
	}
	_ = tx.Commit(context.Background())
}

func (s *Service) insertDestroy(ctx context.Context, conn *pgxpool.Conn, opID, id, repo, correlation, status string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	if err := insertDestroyTx(ctx, tx, opID, id, repo, correlation, status); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	return tx.Commit(ctx)
}

func newUUID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	raw := hex.EncodeToString(buf[:])
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32], nil
}
