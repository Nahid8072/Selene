package refresh

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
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
	"selene/internal/gittransport"
	"selene/internal/register"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSyncAgainstLocalGitBackend(t *testing.T) {
	if out, err := exec.Command("git", "version").Output(); err != nil || !strings.Contains(string(out), "git version 2.43.0") {
		t.Skip("Git 2.43.0 is required")
	}
	pool := testPool(t)
	ctx := context.Background()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	id := newTestID(t)
	root := t.TempDir()
	src := filepath.Join(root, "src")
	repo := filepath.Join(root, id, "repo.git")
	runGit(t, root, "git", "init", "-q", "-b", "main", src)
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "git", "add", "a.txt")
	runGit(t, src, "git", "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "one")
	if err := os.MkdirAll(filepath.Dir(repo), 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "git", "clone", "-q", "--bare", src, repo)
	cert, roots := localCert(t)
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
		raw, err := cmd.Output()
		if err != nil {
			http.Error(w, "backend", http.StatusBadGateway)
			return
		}
		head, body, _ := bytes.Cut(raw, []byte("\r\n\r\n"))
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
	defer srv.Close()
	data := t.TempDir()
	lookup := func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10")}, nil
	}
	reg := &register.Service{DataDir: data, Lookup: lookup, Begin: pool.Begin}
	created, err := reg.Create(ctx, "corr-sync", []byte(`{"name":"Mirror","default_branch":"main","remote_url":"https://origin.test/`+id+`/repo.git"}`))
	if err != nil {
		t.Fatal(err)
	}
	client := &gittransport.Client{Lookup: lookup, Roots: roots, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		if !strings.HasPrefix(address, "192.0.2.10:") {
			t.Errorf("dialed %s", address)
			return nil, gittransportErr()
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	svc := &Service{DataDir: data, Pool: pool, Lookup: lookup, Client: client}
	opID, status, startErr := svc.Start(ctx, created.ID, "corr-sync")
	if startErr != nil || status != "running" || opID == "" {
		t.Fatalf("start = %s %s %v", opID, status, startErr)
	}
	waitOp(t, pool, opID, "succeeded")
	var pin, repoStatus string
	if err := pool.QueryRow(ctx, `SELECT cached_commit, status FROM selene.repositories WHERE id = $1`, created.ID).Scan(&pin, &repoStatus); err != nil {
		t.Fatal(err)
	}
	if repoStatus != "ready" || len(pin) != 40 {
		t.Fatalf("after sync status=%s pin=%s", repoStatus, pin)
	}
	assertMeasured(t, pool, created.ID, filepath.Join(data, "repos", created.ID+".git"))
	again, status, startErr := svc.Start(ctx, created.ID, "corr-sync-2")
	if startErr != nil {
		t.Fatal(startErr)
	}
	waitOp(t, pool, again, "succeeded")
	if _, err := pool.Exec(ctx, `UPDATE selene.operations SET status = 'running', finished_at = NULL, error_code = NULL, error_message = NULL WHERE id = $1`, again); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE selene.repositories SET status = 'syncing' WHERE id = $1`, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var recovered, code string
	if err := pool.QueryRow(ctx, `SELECT status, error_code FROM selene.operations WHERE id = $1`, again).Scan(&recovered, &code); err != nil {
		t.Fatal(err)
	}
	if recovered != "failed" || code != Interrupted {
		t.Fatalf("recovered = %s %s", recovered, code)
	}
	if err := pool.QueryRow(ctx, `SELECT cached_commit, status FROM selene.repositories WHERE id = $1`, created.ID).Scan(&pin, &repoStatus); err != nil {
		t.Fatal(err)
	}
	if repoStatus != "degraded" || len(pin) != 40 {
		t.Fatalf("after recovery status=%s pin=%s", repoStatus, pin)
	}
}

func TestFirstSyncDNSFailureLeavesNoPin(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	safe := func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10")}, nil
	}
	reg := &register.Service{DataDir: data, Lookup: safe, Begin: pool.Begin}
	id := newTestID(t)
	created, err := reg.Create(ctx, "corr-fail", []byte(`{"name":"Fail","default_branch":"main","remote_url":"https://origin.test/`+id+`/repo.git"}`))
	if err != nil {
		t.Fatal(err)
	}
	blocked := make(chan struct{})
	svc := &Service{DataDir: data, Pool: pool, Client: &gittransport.Client{Lookup: func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.1.2.3")}, nil
	}, Dial: func(context.Context, string, string) (net.Conn, error) {
		close(blocked)
		return nil, errGit
	}}}
	opID, _, startErr := svc.Start(ctx, created.ID, "corr-fail")
	if startErr != nil {
		t.Fatal(startErr)
	}
	waitOp(t, pool, opID, "failed")
	select {
	case <-blocked:
		t.Fatal("private DNS result was dialed")
	default:
	}
	var status string
	var pin *string
	if err := pool.QueryRow(ctx, `SELECT status, cached_commit FROM selene.repositories WHERE id = $1`, created.ID).Scan(&status, &pin); err != nil {
		t.Fatal(err)
	}
	if status != "error" || pin != nil {
		t.Fatalf("status=%s pin=%v", status, pin)
	}
	var code string
	if err := pool.QueryRow(ctx, `SELECT error_code FROM selene.operations WHERE id = $1`, opID).Scan(&code); err != nil {
		t.Fatal(err)
	}
	if code != gittransport.RemoteAddressRejected {
		t.Fatalf("code = %s", code)
	}
	var count *int64
	var source string
	if err := pool.QueryRow(ctx, `SELECT object_count, object_count_source FROM selene.cache_entries WHERE repository_id = $1`, created.ID).Scan(&count, &source); err != nil {
		t.Fatal(err)
	}
	if count != nil || source != "unavailable" {
		t.Fatalf("failed sync stored count=%v source=%s", count, source)
	}
}

func TestSHA256Sync(t *testing.T) {
	if out, err := exec.Command("git", "version").Output(); err != nil || !strings.Contains(string(out), "git version 2.43.0") {
		t.Skip("Git 2.43.0 is required")
	}
	pool := testPool(t)
	ctx := context.Background()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	id := newTestID(t)
	root := t.TempDir()
	src := filepath.Join(root, "src")
	repo := filepath.Join(root, id, "repo.git")
	runGit(t, root, "git", "init", "-q", "-b", "main", "--object-format=sha256", src)
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("sha256\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "git", "add", "a.txt")
	runGit(t, src, "git", "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "one")
	if err := os.MkdirAll(filepath.Dir(repo), 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "git", "clone", "-q", "--bare", src, repo)
	format := strings.TrimSpace(string(runGitOut(t, repo, "git", "--git-dir", repo, "rev-parse", "--show-object-format")))
	if format != "sha256" {
		t.Fatalf("origin format = %s", format)
	}
	data := t.TempDir()
	srv, roots := serveProject(t, root)
	defer srv.Close()
	created := registerOrigin(t, pool, data, id)
	svc := originService(t, data, pool, roots, srv)
	opID, _, err := svc.Start(ctx, created, "corr-sha256")
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, pool, opID, "succeeded")
	var pin, status, objectFormat string
	if err := pool.QueryRow(ctx, `
		SELECT r.cached_commit, r.status, c.object_format
		FROM selene.repositories r
		JOIN selene.cache_entries c ON c.repository_id = r.id
		WHERE r.id = $1`, created).Scan(&pin, &status, &objectFormat); err != nil {
		t.Fatal(err)
	}
	if status != "ready" || objectFormat != "sha256" || len(pin) != 64 {
		t.Fatalf("status=%s format=%s pin=%s", status, objectFormat, pin)
	}
	mirror := filepath.Join(data, "repos", created+".git")
	if got := strings.TrimSpace(string(runGitOut(t, mirror, "git", "--git-dir", mirror, "rev-parse", "--show-object-format"))); got != "sha256" {
		t.Fatalf("mirror format = %s", got)
	}
	if got := strings.TrimSpace(string(runGitOut(t, mirror, "git", "--git-dir", mirror, "cat-file", "-t", pin))); got != "commit" {
		t.Fatalf("pin type = %s", got)
	}
	if got := strings.TrimSpace(string(runGitOut(t, mirror, "git", "--git-dir", mirror, "rev-parse", "refs/heads/main"))); got != pin {
		t.Fatalf("ref = %s pin = %s", got, pin)
	}
	assertMeasured(t, pool, created, mirror)
}

func TestRecoveryPreservesPackAndPin(t *testing.T) {
	if out, err := exec.Command("git", "version").Output(); err != nil || !strings.Contains(string(out), "git version 2.43.0") {
		t.Skip("Git 2.43.0 is required")
	}
	pool := testPool(t)
	ctx := context.Background()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	id := newTestID(t)
	root := t.TempDir()
	src := filepath.Join(root, "src")
	repo := filepath.Join(root, id, "repo.git")
	runGit(t, root, "git", "init", "-q", "-b", "main", src)
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "git", "add", "a.txt")
	runGit(t, src, "git", "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "one")
	if err := os.MkdirAll(filepath.Dir(repo), 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "git", "clone", "-q", "--bare", src, repo)
	data := t.TempDir()
	srv, roots := serveProject(t, root)
	defer srv.Close()
	created := registerOrigin(t, pool, data, id)
	svc := originService(t, data, pool, roots, srv)
	opID, _, err := svc.Start(ctx, created, "corr-keep")
	if err != nil {
		t.Fatal(err)
	}
	waitOp(t, pool, opID, "succeeded")
	mirror := filepath.Join(data, "repos", created+".git")
	packDir := filepath.Join(mirror, "objects", "pack")
	entries, err := os.ReadDir(packDir)
	if err != nil {
		t.Fatal(err)
	}
	var packName string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".pack") {
			packName = entry.Name()
			break
		}
	}
	if packName == "" {
		t.Fatal("sync produced no pack")
	}
	keepPath := filepath.Join(packDir, "pack-audit.keep")
	if err := os.WriteFile(keepPath, []byte("selene-sync-"+opID+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	tmpPath := filepath.Join(packDir, "tmp_pack_audit")
	if err := os.WriteFile(tmpPath, []byte("partial"), 0o640); err != nil {
		t.Fatal(err)
	}
	var pinBefore string
	if err := pool.QueryRow(ctx, `SELECT cached_commit FROM selene.repositories WHERE id = $1`, created).Scan(&pinBefore); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE selene.operations SET status = 'running', finished_at = NULL, error_code = NULL, error_message = NULL WHERE id = $1`, opID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE selene.repositories SET status = 'syncing' WHERE id = $1`, created); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE selene.cache_entries SET state = 'warming' WHERE repository_id = $1`, created); err != nil {
		t.Fatal(err)
	}
	if err := svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keepPath); !os.IsNotExist(err) {
		t.Fatal("stale keep file remains")
	}
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatal("stale temporary pack remains")
	}
	if _, err := os.Stat(filepath.Join(packDir, packName)); err != nil {
		t.Fatal("pack file was removed")
	}
	if got := strings.TrimSpace(string(runGitOut(t, mirror, "git", "--git-dir", mirror, "rev-parse", "refs/heads/main"))); got != pinBefore {
		t.Fatalf("ref changed from %s to %s", pinBefore, got)
	}
	var pinAfter, status string
	if err := pool.QueryRow(ctx, `SELECT cached_commit, status FROM selene.repositories WHERE id = $1`, created).Scan(&pinAfter, &status); err != nil {
		t.Fatal(err)
	}
	if pinAfter != pinBefore || status != "degraded" {
		t.Fatalf("after recovery pin=%s status=%s", pinAfter, status)
	}
}

func assertMeasured(t *testing.T, pool *pgxpool.Pool, id, mirror string) {
	t.Helper()
	var count, disk int64
	var countSrc, diskSrc string
	if err := pool.QueryRow(context.Background(), `
		SELECT object_count, object_count_source, disk_bytes, disk_bytes_source
		FROM selene.cache_entries WHERE repository_id = $1`, id).Scan(&count, &countSrc, &disk, &diskSrc); err != nil {
		t.Fatal(err)
	}
	if countSrc != "git_cat_file" || diskSrc != "directory_walk" || count < 1 || disk < 1 || disk == count {
		t.Fatalf("count=%d %s disk=%d %s", count, countSrc, disk, diskSrc)
	}
	out := runGitOut(t, mirror, "git", "--git-dir", mirror, "cat-file", "--batch-check", "--batch-all-objects", "--unordered", "--buffer")
	lines := 0
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if line != "" {
			lines++
		}
	}
	if int64(lines) != count {
		t.Fatalf("stored object_count %d, cat-file lines %d", count, lines)
	}
	listed := runGitOut(t, mirror, "git", "--git-dir", mirror, "rev-list", "refs/heads/main")
	commits := 0
	for _, line := range strings.Split(strings.TrimSuffix(string(listed), "\n"), "\n") {
		if line != "" {
			commits++
		}
	}
	if int64(commits) == count {
		t.Fatalf("object_count %d equals commit count", count)
	}
}

func serveProject(t *testing.T, root string) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	cert, roots := localCert(t)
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
		raw, err := cmd.Output()
		if err != nil {
			http.Error(w, "backend", http.StatusBadGateway)
			return
		}
		head, body, _ := bytes.Cut(raw, []byte("\r\n\r\n"))
		for _, line := range bytes.Split(head, []byte("\r\n")) {
			if bytes.HasPrefix(bytes.ToLower(line), []byte("content-type:")) {
				w.Header().Set("Content-Type", strings.TrimSpace(string(line[len("content-type:"):])))
			}
		}
		_, _ = w.Write(body)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	return srv, roots
}

func registerOrigin(t *testing.T, pool *pgxpool.Pool, data, id string) string {
	t.Helper()
	reg := &register.Service{DataDir: data, Lookup: func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10")}, nil
	}, Begin: pool.Begin}
	created, err := reg.Create(context.Background(), "corr-reg", []byte(`{"name":"Mirror","default_branch":"main","remote_url":"https://origin.test/`+id+`/repo.git"}`))
	if err != nil {
		t.Fatal(err)
	}
	return created.ID
}

func originService(t *testing.T, data string, pool *pgxpool.Pool, roots *x509.CertPool, srv *httptest.Server) *Service {
	t.Helper()
	lookup := func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10")}, nil
	}
	return &Service{DataDir: data, Pool: pool, Lookup: lookup, Client: &gittransport.Client{
		Lookup: lookup,
		Roots:  roots,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if !strings.HasPrefix(address, "192.0.2.10:") {
				t.Errorf("dialed %s", address)
				return nil, errGit
			}
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}}
}

func waitOp(t *testing.T, pool *pgxpool.Pool, id, want string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var status, code string
		_ = pool.QueryRow(context.Background(), `SELECT status, COALESCE(error_code, '') FROM selene.operations WHERE id = $1`, id).Scan(&status, &code)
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
	pool, err := db.OpenPool(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func newTestID(t *testing.T) string {
	t.Helper()
	id, err := newUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func gittransportErr() error { return errGit }

func localCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "origin.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"origin.test"},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	return pair, roots
}
