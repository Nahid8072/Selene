package benchmark

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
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
	"selene/internal/register"
	"selene/internal/workspace"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestExternalSyncAndProvisionWaitForBenchmarkLock(t *testing.T) {
	if out, err := exec.Command("git", "version").Output(); err != nil || !strings.Contains(string(out), "git version 2.43.0") {
		t.Skip("Git 2.43.0 is required")
	}
	raw := os.Getenv("SELENE_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	if err := config.ValidateDatabaseURL(raw); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pool, err := db.OpenPool(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	pathID := randomID(t)
	root := t.TempDir()
	src := filepath.Join(root, "src")
	repo := filepath.Join(root, pathID, "repo.git")
	gitc(t, root, "init", "-q", "-b", "main", src)
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("lock\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, src, "add", "a.txt")
	gitc(t, src, "-c", "user.email=s@localhost", "-c", "user.name=s", "commit", "-q", "-m", "one")
	if err := os.MkdirAll(filepath.Dir(repo), 0o750); err != nil {
		t.Fatal(err)
	}
	gitc(t, root, "clone", "-q", "--bare", src, repo)
	cert, roots := testCert(t)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cmd := exec.Command("git", "http-backend")
		cmd.Env = append(os.Environ(),
			"GIT_PROJECT_ROOT="+root,
			"GIT_HTTP_EXPORT_ALL=1",
			"REQUEST_METHOD="+r.Method,
			"PATH_INFO="+r.URL.Path,
			"QUERY_STRING="+r.URL.RawQuery,
			"GIT_PROTOCOL="+r.Header.Get("Git-Protocol"),
			"CONTENT_TYPE="+r.Header.Get("Content-Type"),
		)
		if r.Method == http.MethodPost {
			buf := new(bytes.Buffer)
			_, _ = buf.ReadFrom(r.Body)
			cmd.Stdin = bytes.NewReader(buf.Bytes())
		}
		out, err := cmd.Output()
		if err != nil {
			http.Error(w, "backend", http.StatusBadGateway)
			return
		}
		head, body, _ := bytes.Cut(out, []byte("\r\n\r\n"))
		for _, line := range bytes.Split(head, []byte("\r\n")) {
			lower := bytes.ToLower(line)
			if bytes.HasPrefix(lower, []byte("content-type:")) {
				w.Header().Set("Content-Type", strings.TrimSpace(string(line[len("content-type:"):])))
			}
		}
		_, _ = w.Write(body)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	lookup := func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10")}, nil
	}
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if !strings.HasPrefix(address, "192.0.2.10:") {
			t.Errorf("dialed %s", address)
			return nil, errGit
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	data := t.TempDir()
	reg := &register.Service{DataDir: data, Lookup: lookup, Begin: pool.Begin}
	created, regErr := reg.Create(ctx, "corr-lock", []byte(`{"name":"Lock","default_branch":"main","remote_url":"https://origin.test/`+pathID+`/repo.git"}`))
	if regErr != nil {
		t.Fatal(regErr)
	}
	client := &gittransport.Client{Lookup: lookup, Roots: roots, Dial: dial}
	syncer := &refresh.Service{DataDir: data, Pool: pool, Lookup: lookup, Client: client, Root: ctx}
	opID, status, startErr := syncer.Start(ctx, created.ID, "corr-lock-1")
	if startErr != nil || status != "running" {
		t.Fatalf("prime sync %s %v", status, startErr)
	}
	waitStatus(t, pool, opID, "succeeded")
	var pin string
	if err := pool.QueryRow(ctx, `SELECT cached_commit FROM selene.repositories WHERE id=$1`, created.ID).Scan(&pin); err != nil || len(pin) != 40 {
		t.Fatalf("pin %s %v", pin, err)
	}

	holder, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dblock.Release(holder)
	if err := dblock.LockExclusive(ctx, holder, dblock.CheckoutClass, created.ID); err != nil {
		t.Fatal(err)
	}
	unlocked := false
	defer func() {
		if !unlocked {
			_ = dblock.UnlockExclusive(context.Background(), holder, dblock.CheckoutClass, created.ID)
		}
	}()

	secondID, status, startErr := syncer.Start(ctx, created.ID, "corr-lock-2")
	if startErr != nil || status != "running" {
		t.Fatalf("blocked sync start %s %v", status, startErr)
	}
	ws := &workspace.Service{Pool: pool, DataDir: data, Root: ctx}
	type createdWS struct {
		accepted workspace.Accepted
		err      *workspace.Error
	}
	done := make(chan createdWS, 1)
	go func() {
		accepted, err := ws.Create(context.Background(), "corr-lock-ws", []byte(`{"repository_id":"`+created.ID+`","commit_sha":"`+pin+`","name":"probe"}`))
		done <- createdWS{accepted, err}
	}()
	time.Sleep(800 * time.Millisecond)
	select {
	case result := <-done:
		t.Fatalf("provision returned while 160004 was held: %+v %v", result.accepted, result.err)
	default:
	}
	var syncStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM selene.operations WHERE id=$1`, secondID).Scan(&syncStatus); err != nil {
		t.Fatal(err)
	}
	if syncStatus != "running" {
		t.Fatalf("sync status while locked = %s", syncStatus)
	}
	var waiting int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_locks
		WHERE locktype = 'advisory' AND classid = $1 AND objid = hashtext($2) AND NOT granted`,
		dblock.CheckoutClass, created.ID).Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	if waiting < 2 {
		t.Fatalf("waiting advisory locks = %d", waiting)
	}

	if err := dblock.UnlockExclusive(ctx, holder, dblock.CheckoutClass, created.ID); err != nil {
		t.Fatal(err)
	}
	unlocked = true
	waitStatus(t, pool, secondID, "succeeded")
	var result createdWS
	select {
	case result = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("provision did not proceed after unlock")
	}
	if result.err != nil {
		t.Fatal(result.err)
	}
	waitWorkspace(t, pool, result.accepted.WorkspaceID, "ready")
	destroyed, destroyErr := ws.Destroy(context.Background(), result.accepted.WorkspaceID, "corr-lock-del")
	if destroyErr != nil {
		t.Fatal(destroyErr)
	}
	waitStatus(t, pool, destroyed.OperationID, "succeeded")
}

func randomID(t *testing.T) string {
	t.Helper()
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(buf[:])
}

func waitStatus(t *testing.T, pool *pgxpool.Pool, id, want string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var status, code string
		_ = pool.QueryRow(context.Background(), `SELECT status, COALESCE(error_code, '') FROM selene.operations WHERE id=$1`, id).Scan(&status, &code)
		if status == want {
			return
		}
		if status == "failed" {
			t.Fatalf("operation %s failed with %s", id, code)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("operation timed out")
}

func waitWorkspace(t *testing.T, pool *pgxpool.Pool, id, want string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var status string
		err := pool.QueryRow(context.Background(), `SELECT status FROM selene.workspaces WHERE id=$1`, id).Scan(&status)
		if err == nil && status == want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("workspace timed out")
}
