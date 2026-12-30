//go:build linux

package workspace

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"selene/internal/config"
	"selene/internal/db"
	"selene/internal/dblock"
	"selene/internal/gittransport"
	"selene/internal/refresh"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sys/unix"
)

func TestProvisionSHA1OlderCommitAndSHA256(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	sha1 := seedMirror(t, dir, "sha1")
	sha256 := seedMirror(t, dir, "sha256")
	insertRepo(t, pool, sha1)
	insertRepo(t, pool, sha256)
	svc := &Service{Pool: pool, DataDir: dir, Root: context.Background()}

	older := provision(t, svc, sha1.repo, sha1.parent, "older")
	waitReady(t, pool, older.WorkspaceID, sha1.parent)
	assertHead(t, dir, older.WorkspaceID, sha1.parent)
	assertAlternates(t, dir, older.WorkspaceID, sha1.mirror)

	current := provision(t, svc, sha1.repo, sha1.tip, "current")
	waitReady(t, pool, current.WorkspaceID, sha1.tip)
	if older.WorkspaceID == current.WorkspaceID {
		t.Fatal("workspaces were not independent")
	}
	assertLeaseCount(t, pool, sha1.repo, 2)

	wide := provision(t, svc, sha256.repo, sha256.tip, "wide")
	waitReady(t, pool, wide.WorkspaceID, sha256.tip)
	format := gitOut(t, filepath.Join(dir, "workspaces", wide.WorkspaceID), "rev-parse", "--show-object-format")
	if format != "sha256" {
		t.Fatalf("format %s", format)
	}
}

func TestRejectsBranchInvalidSHAAndMissingCache(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	repo := seedMirror(t, dir, "sha1")
	insertRepo(t, pool, repo)
	svc := &Service{Pool: pool, DataDir: dir, Root: context.Background()}
	if _, err := svc.Create(context.Background(), "c1", body(repo.repo, "main", "bad")); err == nil || err.Code != InvalidCommitSHA {
		t.Fatalf("%v", err)
	}
	if _, err := svc.Create(context.Background(), "c2", body(repo.repo, strings.Repeat("ab", 20), "bad")); err == nil || err.Code != CacheNotReady {
		t.Fatalf("%v", err)
	}
	if _, err := svc.Create(context.Background(), "c3", body("missing-repo", repo.tip, "bad")); err == nil || err.Code != NotFound {
		t.Fatalf("%v", err)
	}
	_, err := pool.Exec(context.Background(), `UPDATE selene.repositories SET status = 'syncing' WHERE id = $1`, repo.repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(context.Background(), "c4", body(repo.repo, repo.tip, "bad")); err == nil || err.Code != SyncInProgress {
		t.Fatalf("%v", err)
	}
}

func TestWorkspaceWriteDoesNotModifyMirror(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	repo := seedMirror(t, dir, "sha1")
	insertRepo(t, pool, repo)
	svc := &Service{Pool: pool, DataDir: dir, Root: context.Background()}
	accepted := provision(t, svc, repo.repo, repo.tip, "write")
	waitReady(t, pool, accepted.WorkspaceID, repo.tip)
	ws := filepath.Join(dir, "workspaces", accepted.WorkspaceID)
	gitOK(t, ws, "commit", "--allow-empty", "-m", "local")
	local := gitOut(t, ws, "rev-parse", "HEAD")
	if local == repo.tip {
		t.Fatal("workspace HEAD did not move")
	}
	if gitOut(t, repo.mirror, "--git-dir", repo.mirror, "rev-parse", "refs/heads/main") != repo.tip {
		t.Fatal("mirror HEAD changed")
	}
	cmd := exec.Command("git", "--git-dir", repo.mirror, "cat-file", "-t", local)
	cmd.Env = testGitEnv(t.TempDir())
	if err := cmd.Run(); err == nil {
		t.Fatal("mirror contains the workspace commit")
	}
}

func TestConcurrentProvisionAndCheckoutLock(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	repo := seedMirror(t, dir, "sha1")
	insertRepo(t, pool, repo)
	svc := &Service{Pool: pool, DataDir: dir, Root: context.Background()}
	holder, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := dblock.LockExclusive(context.Background(), holder, dblock.CheckoutClass, repo.repo); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	_, apiErr := svc.Create(ctx, "blocked", body(repo.repo, repo.tip, "blocked"))
	cancel()
	if apiErr == nil || apiErr.Code != GitTimeout {
		t.Fatalf("%v", apiErr)
	}
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM selene.workspaces WHERE repository_id = $1`, repo.repo).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("workspace rows during cancelled wait = %d", n)
	}
	if err := dblock.UnlockExclusive(context.Background(), holder, dblock.CheckoutClass, repo.repo); err != nil {
		t.Fatal(err)
	}
	dblock.Release(holder)

	done := make(chan Accepted, 2)
	for i := 0; i < 2; i++ {
		go func() {
			accepted, err := svc.Create(context.Background(), "concurrent", body(repo.repo, repo.tip, "concurrent"))
			if err != nil {
				t.Errorf("%v", err)
				done <- Accepted{}
				return
			}
			done <- accepted
		}()
	}
	first, second := <-done, <-done
	if first.WorkspaceID == "" || second.WorkspaceID == "" || first.WorkspaceID == second.WorkspaceID {
		t.Fatalf("%+v %+v", first, second)
	}
	waitReady(t, pool, first.WorkspaceID, repo.tip)
	waitReady(t, pool, second.WorkspaceID, repo.tip)
	other, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer dblock.Release(other)
	ok, err := dblock.TryExclusive(context.Background(), other, dblock.CheckoutClass, repo.repo)
	if err != nil || !ok {
		t.Fatalf("checkout lock still held ok=%v err=%v", ok, err)
	}
	_ = dblock.UnlockExclusive(context.Background(), other, dblock.CheckoutClass, repo.repo)
	count, err := dblock.AdvisoryCount(context.Background(), other)
	if err != nil || count != 0 {
		t.Fatalf("locks=%d err=%v", count, err)
	}
}

func TestFailedProvisionKeepsCleanupLeaseAndDelete(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	repo := seedMirror(t, dir, "sha1")
	insertRepo(t, pool, repo)
	svc := &Service{Pool: pool, DataDir: dir, Root: context.Background()}
	checkoutMu.Lock()
	checkoutOverride = PathRejected
	checkoutMu.Unlock()
	removeMu.Lock()
	previous := removeWorkspace
	removeWorkspace = func(string, string) error { return errGit }
	removeMu.Unlock()
	t.Cleanup(func() {
		checkoutMu.Lock()
		checkoutOverride = ""
		checkoutMu.Unlock()
		removeMu.Lock()
		removeWorkspace = previous
		removeMu.Unlock()
	})
	accepted := provision(t, svc, repo.repo, repo.tip, "fail")
	waitStatus(t, pool, accepted.WorkspaceID, "failed")
	var pending bool
	var unreleased bool
	if err := pool.QueryRow(context.Background(), `
		SELECT cleanup_pending, released_at IS NULL
		FROM selene.cache_leases WHERE workspace_id = $1`, accepted.WorkspaceID).Scan(&pending, &unreleased); err != nil {
		t.Fatal(err)
	}
	if !pending || !unreleased {
		t.Fatalf("pending=%v unreleased=%v", pending, unreleased)
	}
	var sawDestroying bool
	removeMu.Lock()
	removeWorkspace = previous
	removeMu.Unlock()
	destroyed, err := svc.Destroy(context.Background(), accepted.WorkspaceID, "delete-failed")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var status string
		if err := pool.QueryRow(context.Background(), `SELECT status FROM selene.workspaces WHERE id = $1`, accepted.WorkspaceID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status == "destroying" {
			sawDestroying = true
		}
		if status == "destroyed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if sawDestroying {
		t.Fatal("failed workspace entered destroying")
	}
	waitStatus(t, pool, accepted.WorkspaceID, "destroyed")
	if err := pool.QueryRow(context.Background(), `
		SELECT released_at IS NOT NULL FROM selene.cache_leases WHERE workspace_id = $1`, accepted.WorkspaceID).Scan(&unreleased); err != nil {
		t.Fatal(err)
	}
	if !unreleased {
		t.Fatal("lease was not released")
	}
	again, err := svc.Destroy(context.Background(), accepted.WorkspaceID, "delete-again")
	if err != nil {
		t.Fatal(err)
	}
	if again.OperationID == destroyed.OperationID {
		t.Fatal("repeated destroy reused the operation")
	}
	var released int
	if err := pool.QueryRow(context.Background(), `
		SELECT count(*) FROM selene.cache_leases
		WHERE workspace_id = $1 AND released_at IS NOT NULL`, accepted.WorkspaceID).Scan(&released); err != nil {
		t.Fatal(err)
	}
	if released != 1 {
		t.Fatalf("released leases = %d", released)
	}
}

func TestRecoveryDoesNotMarkInterruptedSuccess(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	repo := seedMirror(t, dir, "sha1")
	insertRepo(t, pool, repo)
	svc := &Service{Pool: pool, DataDir: dir, Root: context.Background()}
	ws := newID(t)
	op := newID(t)
	lease := newID(t)
	if err := createWorkspaceDir(dir, ws); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(dir, "workspaces", ws)
	if err := provisionGit(context.Background(), dir, ws, workspace, filepath.Join(repo.mirror, "objects"), "sha1", repo.tip); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := startProvision(ctx, tx, ws, lease, op, newID(t), newID(t), newID(t), repo.repo, "recover", repo.tip, nil, "recover"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var status, code, opStatus, opCode string
	if err := pool.QueryRow(ctx, `SELECT status, error_code FROM selene.workspaces WHERE id = $1`, ws).Scan(&status, &code); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || code != NeedsReconciliation {
		t.Fatalf("workspace %s %s", status, code)
	}
	if err := pool.QueryRow(ctx, `SELECT status, error_code FROM selene.operations WHERE id = $1`, op).Scan(&opStatus, &opCode); err != nil {
		t.Fatal(err)
	}
	if opStatus != "failed" || opCode != NeedsReconciliation {
		t.Fatalf("operation %s %s", opStatus, opCode)
	}
	absent, err := workspaceAbsent(dir, ws)
	if err != nil || absent {
		t.Fatal("recovery removed a matching workspace")
	}

	destroyOp := newID(t)
	if _, err := pool.Exec(ctx, `UPDATE selene.workspaces SET status = 'destroying' WHERE id = $1`, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO selene.operations
			(id, type, status, repository_id, workspace_id, correlation_id, started_at)
		VALUES ($1, 'workspace_destroy', 'running', $2, $3, 'recover-destroy', now())`, destroyOp, repo.repo, ws); err != nil {
		t.Fatal(err)
	}
	if err := svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status, COALESCE(error_code, '') FROM selene.operations WHERE id = $1`, destroyOp).Scan(&opStatus, &opCode); err != nil {
		t.Fatal(err)
	}
	if opStatus != "failed" || opCode != Interrupted {
		t.Fatalf("destroy recovery %s %s", opStatus, opCode)
	}
	waitStatus(t, pool, ws, "destroyed")
}

func TestHookIsolation(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	repo := seedMirror(t, dir, "sha1")
	insertRepo(t, pool, repo)
	home := t.TempDir()
	hooks := filepath.Join(home, "hooks")
	if err := os.Mkdir(hooks, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\nexit 1\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[core]\n\thooksPath = "+hooks+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	svc := &Service{Pool: pool, DataDir: dir, Root: context.Background()}
	accepted := provision(t, svc, repo.repo, repo.tip, "hooks")
	waitReady(t, pool, accepted.WorkspaceID, repo.tip)
}

func TestReplacementBlocksLeaseRelease(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	repo := seedMirror(t, dir, "sha1")
	insertRepo(t, pool, repo)
	svc := &Service{Pool: pool, DataDir: dir, Root: context.Background()}
	accepted := provision(t, svc, repo.repo, repo.tip, "race")
	waitReady(t, pool, accepted.WorkspaceID, repo.tip)
	nested := filepath.Join(dir, "workspaces", accepted.WorkspaceID, "nested")
	if err := os.Mkdir(nested, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "secret.txt"), []byte("secret"), 0o640); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o640); err != nil {
		t.Fatal(err)
	}
	dirHookMu.Lock()
	beforeDirOpen = func(dirfd int, name string) {
		if name != "nested" {
			return
		}
		_ = unix.Renameat(dirfd, name, dirfd, "nested.orig")
		_ = unix.Symlinkat(outside, dirfd, name)
	}
	dirHookMu.Unlock()
	t.Cleanup(func() {
		dirHookMu.Lock()
		beforeDirOpen = nil
		dirHookMu.Unlock()
	})
	destroyed, err := svc.Destroy(context.Background(), accepted.WorkspaceID, "race-delete")
	if err != nil {
		t.Fatal(err)
	}
	waitOperation(t, pool, destroyed.OperationID, "failed")
	var pending, unreleased bool
	var status, opStatus string
	if err := pool.QueryRow(context.Background(), `
		SELECT cleanup_pending, released_at IS NULL FROM selene.cache_leases
		WHERE workspace_id = $1`, accepted.WorkspaceID).Scan(&pending, &unreleased); err != nil {
		t.Fatal(err)
	}
	if !pending || !unreleased {
		t.Fatalf("pending=%v unreleased=%v", pending, unreleased)
	}
	if err := pool.QueryRow(context.Background(), `SELECT status FROM selene.workspaces WHERE id = $1`, accepted.WorkspaceID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status == "destroyed" {
		t.Fatal("lease cleanup marked the workspace destroyed")
	}
	if err := pool.QueryRow(context.Background(), `SELECT status FROM selene.operations WHERE id = $1`, destroyed.OperationID).Scan(&opStatus); err != nil {
		t.Fatal(err)
	}
	if opStatus == "succeeded" {
		t.Fatal("unsafe cleanup was reported as success")
	}
	got, readErr := os.ReadFile(keep)
	if readErr != nil || string(got) != "keep" {
		t.Fatalf("symlink target = %q %v", got, readErr)
	}
}

func TestAbsentDirectoryRecoveryReleasesLeaseOnce(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	repo := seedMirror(t, dir, "sha1")
	insertRepo(t, pool, repo)
	svc := &Service{Pool: pool, DataDir: dir, Root: context.Background()}
	ws := newID(t)
	op := newID(t)
	lease := newID(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := startProvision(ctx, tx, ws, lease, op, newID(t), newID(t), newID(t), repo.repo, "partial", repo.tip, nil, "absent"); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := createWorkspaceDir(dir, ws); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workspaces", ws, "partial"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := removeWorkspaceDir(dir, ws); err != nil {
		t.Fatal(err)
	}
	absent, err := workspaceAbsent(dir, ws)
	if err != nil || !absent {
		t.Fatalf("absent=%v err=%v", absent, err)
	}
	var leaseCount int
	if err := pool.QueryRow(ctx, `SELECT lease_count FROM selene.cache_entries WHERE repository_id = $1`, repo.repo).Scan(&leaseCount); err != nil {
		t.Fatal(err)
	}
	if leaseCount != 1 {
		t.Fatalf("lease_count before recovery = %d", leaseCount)
	}
	if err := svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	assertAbsentRecovery(t, pool, repo.repo, ws, op)
	var releasedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT released_at FROM selene.cache_leases WHERE id = $1`, lease).Scan(&releasedAt); err != nil {
		t.Fatal(err)
	}
	if err := svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	assertAbsentRecovery(t, pool, repo.repo, ws, op)
	var releasedAgain time.Time
	var releaseEvents int
	if err := pool.QueryRow(ctx, `SELECT released_at FROM selene.cache_leases WHERE id = $1`, lease).Scan(&releasedAgain); err != nil {
		t.Fatal(err)
	}
	if !releasedAgain.Equal(releasedAt) {
		t.Fatal("repeated recovery changed the lease release")
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM selene.operation_events
		WHERE workspace_id = $1 AND event_type = 'cache_lease_released'`, ws).Scan(&releaseEvents); err != nil {
		t.Fatal(err)
	}
	if releaseEvents != 1 {
		t.Fatalf("release events = %d", releaseEvents)
	}
}

func assertAbsentRecovery(t *testing.T, pool *pgxpool.Pool, repo, ws, op string) {
	t.Helper()
	var status, code, opStatus, opCode string
	var pending bool
	var released bool
	var leases, leaseCount, completed int
	ctx := context.Background()
	if err := pool.QueryRow(ctx, `SELECT status, error_code FROM selene.workspaces WHERE id = $1`, ws).Scan(&status, &code); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || code != Interrupted {
		t.Fatalf("workspace %s %s", status, code)
	}
	if err := pool.QueryRow(ctx, `SELECT status, error_code FROM selene.operations WHERE id = $1`, op).Scan(&opStatus, &opCode); err != nil {
		t.Fatal(err)
	}
	if opStatus != "failed" || opCode != Interrupted {
		t.Fatalf("operation %s %s", opStatus, opCode)
	}
	if err := pool.QueryRow(ctx, `
		SELECT cleanup_pending, released_at IS NOT NULL FROM selene.cache_leases WHERE workspace_id = $1`, ws).Scan(&pending, &released); err != nil {
		t.Fatal(err)
	}
	if pending || !released {
		t.Fatalf("pending=%v released=%v", pending, released)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM selene.cache_leases WHERE repository_id = $1 AND released_at IS NULL`, repo).Scan(&leases); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT lease_count FROM selene.cache_entries WHERE repository_id = $1`, repo).Scan(&leaseCount); err != nil {
		t.Fatal(err)
	}
	if leases != 0 || leaseCount != 0 {
		t.Fatalf("unreleased=%d lease_count=%d", leases, leaseCount)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM selene.operation_events
		WHERE workspace_id = $1 AND event_type = 'workspace_provision_completed'`, ws).Scan(&completed); err != nil {
		t.Fatal(err)
	}
	if completed != 0 {
		t.Fatal("recovery recorded a successful provision")
	}
}

func TestSyncWaitsForSharedProvisionLock(t *testing.T) {
	pool := openPool(t)
	dir := t.TempDir()
	repo := newID(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		INSERT INTO selene.repositories
			(id, name, remote_url, provider, default_branch, status, cache_path)
		VALUES ($1, $1, $2, 'other', 'main', 'registered', $3)`,
		repo, "https://selene-audit.invalid/"+repo+".git", "repos/"+repo+".git"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO selene.cache_entries
			(repository_id, state, object_count, object_count_source, disk_bytes, disk_bytes_source, lease_count)
		VALUES ($1, 'empty', NULL, 'unavailable', NULL, 'unavailable', 0)`, repo); err != nil {
		t.Fatal(err)
	}
	holder, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = dblock.UnlockShared(context.Background(), holder, dblock.CheckoutClass, repo)
		dblock.Release(holder)
	}()
	if err := dblock.LockShared(ctx, holder, dblock.CheckoutClass, repo); err != nil {
		t.Fatal(err)
	}
	syncer := &refresh.Service{Pool: pool, DataDir: dir, Root: ctx, Lookup: gittransport.DefaultLookup}
	first, status, err := syncer.Start(ctx, repo, "sync-held")
	if err != nil {
		t.Fatal(err)
	}
	if status != "running" {
		t.Fatalf("first sync status %s", status)
	}
	second, secondStatus, err := syncer.Start(ctx, repo, "sync-join")
	if err != nil {
		t.Fatal(err)
	}
	if second != first || secondStatus != "running" {
		t.Fatalf("join %s %s, want %s running", second, secondStatus, first)
	}
	time.Sleep(300 * time.Millisecond)
	mirror := filepath.Join(dir, "repos", repo+".git")
	if _, err := os.Lstat(mirror); !os.IsNotExist(err) {
		t.Fatalf("mirror existed while provision lock was held: %v", err)
	}
	var ops int
	var opStatus string
	if err := pool.QueryRow(ctx, `
		SELECT count(*), min(status) FROM selene.operations
		WHERE repository_id = $1 AND type = 'repository_sync'`, repo).Scan(&ops, &opStatus); err != nil {
		t.Fatal(err)
	}
	if ops != 1 || opStatus != "running" {
		t.Fatalf("ops=%d status=%s", ops, opStatus)
	}
	if err := dblock.UnlockShared(ctx, holder, dblock.CheckoutClass, repo); err != nil {
		t.Fatal(err)
	}
	n, err := dblock.AdvisoryCount(ctx, holder)
	if err != nil || n != 0 {
		t.Fatalf("holder locks=%d err=%v", n, err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if err := pool.QueryRow(ctx, `SELECT status FROM selene.operations WHERE id = $1`, first).Scan(&opStatus); err != nil {
			t.Fatal(err)
		}
		if opStatus != "running" && opStatus != "accepted" && opStatus != "needs_reconciliation" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if opStatus == "running" || opStatus == "succeeded" {
		t.Fatalf("sync after release status %s", opStatus)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM selene.operations
		WHERE repository_id = $1 AND type = 'repository_sync'`, repo).Scan(&ops); err != nil {
		t.Fatal(err)
	}
	if ops != 1 {
		t.Fatalf("sync operations = %d", ops)
	}
}

type seeded struct {
	repo, mirror, tip, parent string
}

func seedMirror(t *testing.T, dataDir, format string) seeded {
	t.Helper()
	repoID := newID(t)
	work := filepath.Join(t.TempDir(), "src")
	mirror := filepath.Join(dataDir, "repos", repoID+".git")
	if err := os.MkdirAll(filepath.Dir(mirror), 0o750); err != nil {
		t.Fatal(err)
	}
	gitOK(t, "", "init", "--object-format="+format, "--bare", mirror)
	gitOK(t, "", "init", "--object-format="+format, work)
	if err := os.WriteFile(filepath.Join(work, "README"), []byte("one"), 0o640); err != nil {
		t.Fatal(err)
	}
	gitOK(t, work, "add", "README")
	gitOK(t, work, "commit", "-m", "one")
	parent := gitOut(t, work, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(work, "README"), []byte("two"), 0o640); err != nil {
		t.Fatal(err)
	}
	gitOK(t, work, "add", "README")
	gitOK(t, work, "commit", "-m", "two")
	tip := gitOut(t, work, "rev-parse", "HEAD")
	gitOK(t, work, "remote", "add", "origin", mirror)
	gitOK(t, work, "push", "origin", "HEAD:refs/heads/main")
	return seeded{repo: repoID, mirror: mirror, tip: tip, parent: parent}
}

func insertRepo(t *testing.T, pool *pgxpool.Pool, repo seeded) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO selene.repositories
			(id, name, remote_url, provider, default_branch, status, cached_commit, cache_path)
		VALUES ($1, $2, $3, 'other', 'main', 'ready', $4, $5)`,
		repo.repo, repo.repo, "https://example.com/"+repo.repo+".git", repo.tip, "repos/"+repo.repo+".git")
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(context.Background(), `
		INSERT INTO selene.cache_entries
			(repository_id, state, object_format, object_count, object_count_source, disk_bytes, disk_bytes_source, lease_count)
		VALUES ($1, 'ready', $2, NULL, 'unavailable', NULL, 'unavailable', 0)`,
		repo.repo, objectFormat(repo.tip))
	if err != nil {
		t.Fatal(err)
	}
}

func objectFormat(sha string) string {
	if len(sha) == 64 {
		return "sha256"
	}
	return "sha1"
}

func provision(t *testing.T, svc *Service, repo, sha, name string) Accepted {
	t.Helper()
	accepted, err := svc.Create(context.Background(), "corr-"+name, body(repo, sha, name))
	if err != nil {
		t.Fatal(err)
	}
	return accepted
}

func body(repo, sha, name string) []byte {
	raw, _ := json.Marshal(map[string]string{"repository_id": repo, "commit_sha": sha, "name": name})
	return raw
}

func waitReady(t *testing.T, pool *pgxpool.Pool, id, sha string) {
	t.Helper()
	waitStatus(t, pool, id, "ready")
	var got string
	if err := pool.QueryRow(context.Background(), `SELECT base_commit FROM selene.workspaces WHERE id = $1`, id).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != sha {
		t.Fatalf("base %s", got)
	}
}

func waitOperation(t *testing.T, pool *pgxpool.Pool, id, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var status string
	for time.Now().Before(deadline) {
		err := pool.QueryRow(context.Background(), `SELECT status FROM selene.operations WHERE id = $1`, id).Scan(&status)
		if err == nil && status == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("operation status %s, want %s", status, want)
}

func waitStatus(t *testing.T, pool *pgxpool.Pool, id, want string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var status, code string
	for time.Now().Before(deadline) {
		err := pool.QueryRow(context.Background(), `
			SELECT status, COALESCE(error_code, '') FROM selene.workspaces WHERE id = $1`, id).Scan(&status, &code)
		if err == nil && status == want {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("status %s code %s, want %s", status, code, want)
}

func assertHead(t *testing.T, dataDir, id, sha string) {
	t.Helper()
	ws := filepath.Join(dataDir, "workspaces", id)
	if gitOut(t, ws, "rev-parse", "HEAD") != sha {
		t.Fatal("HEAD mismatch")
	}
	cmd := exec.Command("git", "-C", ws, "symbolic-ref", "-q", "HEAD")
	cmd.Env = testGitEnv(t.TempDir())
	if err := cmd.Run(); err == nil {
		t.Fatal("HEAD is not detached")
	}
}

func assertAlternates(t *testing.T, dataDir, id, mirror string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dataDir, "workspaces", id, ".git", "objects", "info", "alternates"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != filepath.Join(mirror, "objects") {
		t.Fatalf("alternates %q", raw)
	}
}

func assertLeaseCount(t *testing.T, pool *pgxpool.Pool, repo string, want int) {
	t.Helper()
	var got int
	if err := pool.QueryRow(context.Background(), `SELECT lease_count FROM selene.cache_entries WHERE repository_id = $1`, repo).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("lease_count %d", got)
	}
}

func openPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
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
	return pool
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := newUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func gitOK(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := []string{"-c", "user.name=Selene", "-c", "user.email=selene@example.com", "-c", "commit.gpgsign=false"}
	if dir != "" {
		full = append([]string{"-C", dir}, full...)
	}
	full = append(full, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = testGitEnv(t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := []string{"-C", dir}
	if len(args) > 0 && args[0] == "--git-dir" {
		full = args
	} else {
		full = append(full, args...)
	}
	cmd := exec.Command("git", full...)
	cmd.Env = testGitEnv(t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v", err)
	}
	return strings.TrimSpace(string(out))
}

func testGitEnv(home string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Selene",
		"GIT_AUTHOR_EMAIL=selene@example.com",
		"GIT_COMMITTER_NAME=Selene",
		"GIT_COMMITTER_EMAIL=selene@example.com",
	}
}
