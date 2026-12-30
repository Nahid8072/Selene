package httpapi

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"selene/internal/config"
	"selene/internal/db"
	"selene/internal/gittransport"
	"selene/internal/refresh"
	"selene/internal/register"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestConcurrentSyncJoinsOneOperation(t *testing.T) {
	if out, err := exec.Command("git", "version").Output(); err != nil || !strings.Contains(string(out), "git version 2.43.0") {
		t.Skip("Git 2.43.0 is required")
	}
	pool := auditPool(t)
	ctx := context.Background()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	id := auditID(t)
	root := t.TempDir()
	src := filepath.Join(root, "src")
	repo := filepath.Join(root, id, "repo.git")
	auditGit(t, root, "git", "init", "-q", "-b", "main", src)
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("join\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	auditGit(t, src, "git", "add", "a.txt")
	auditGit(t, src, "git", "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "one")
	if err := os.MkdirAll(filepath.Dir(repo), 0o750); err != nil {
		t.Fatal(err)
	}
	auditGit(t, root, "git", "clone", "-q", "--bare", src, repo)
	var posts int
	var postMu sync.Mutex
	cert, roots := auditCert(t)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			postMu.Lock()
			posts++
			postMu.Unlock()
		}
		cmd := exec.Command("git", "http-backend")
		cmd.Env = append(os.Environ(), "GIT_PROJECT_ROOT="+root, "GIT_HTTP_EXPORT_ALL=1", "REQUEST_METHOD="+r.Method, "PATH_INFO="+r.URL.Path, "QUERY_STRING="+r.URL.RawQuery, "GIT_PROTOCOL="+r.Header.Get("Git-Protocol"), "CONTENT_TYPE="+r.Header.Get("Content-Type"))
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
	defer srv.Close()
	data := t.TempDir()
	lookup := func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10")}, nil
	}
	reg := &register.Service{DataDir: data, Lookup: lookup, Begin: pool.Begin}
	created, err := reg.Create(ctx, "corr-join", []byte(`{"name":"Join","default_branch":"main","remote_url":"https://origin.test/`+id+`/repo.git"}`))
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	passed := make(chan struct{})
	var once sync.Once
	svc := &refresh.Service{DataDir: data, Pool: pool, Lookup: gittransport.Lookup(lookup), Client: &gittransport.Client{
		Lookup: lookup,
		Roots:  roots,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			once.Do(func() {
				close(started)
				<-passed
			})
			if !strings.HasPrefix(address, "192.0.2.10:") {
				t.Errorf("dialed %s", address)
			}
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}}
	handler := Handler{Sync: svc}.Routes()
	first := make(chan auditResult, 1)
	go func() {
		first <- postSync(handler, created.ID)
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("sync did not reach the origin")
	}
	one := <-first
	two := postSync(handler, created.ID)
	if one.code != http.StatusAccepted || two.code != http.StatusAccepted {
		t.Fatalf("statuses %d %d bodies %s %s", one.code, two.code, one.body, two.body)
	}
	if one.id == "" || one.id != two.id {
		t.Fatalf("operation ids %q %q", one.id, two.id)
	}
	var count *int64
	if err := pool.QueryRow(ctx, `SELECT object_count FROM selene.cache_entries WHERE repository_id = $1`, created.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != nil {
		t.Fatalf("in-flight object_count = %v", *count)
	}
	close(passed)
	waitAudit(t, pool, one.id)
	postMu.Lock()
	gotPosts := posts
	postMu.Unlock()
	if gotPosts != 1 {
		t.Fatalf("upload-pack requests = %d", gotPosts)
	}
	var ops, events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.operations WHERE repository_id = $1 AND type = 'repository_sync'`, created.ID).Scan(&ops); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.operation_events WHERE repository_id = $1 AND event_type = 'cache_warm_started'`, created.ID).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if ops != 1 || events != 1 {
		t.Fatalf("operations=%d events=%d", ops, events)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var locked bool
		if err := pool.QueryRow(ctx, `SELECT pg_try_advisory_lock(160002, hashtext($1))`, created.ID).Scan(&locked); err != nil {
			t.Fatal(err)
		}
		if locked {
			_, _ = pool.Exec(ctx, `SELECT pg_advisory_unlock(160002, hashtext($1))`, created.ID)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("advisory lock was not released")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type auditResult struct {
	code int
	id   string
	body string
}

func postSync(handler http.Handler, id string) auditResult {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/repositories/"+id+"/sync", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var body struct {
		OperationID string `json:"operation_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return auditResult{code: rec.Code, id: body.OperationID, body: rec.Body.String()}
}

func waitAudit(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var status, code string
		_ = pool.QueryRow(context.Background(), `SELECT status, COALESCE(error_code, '') FROM selene.operations WHERE id = $1`, id).Scan(&status, &code)
		if status == "succeeded" {
			return
		}
		if status == "failed" {
			t.Fatalf("operation failed with %s", code)
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("operation timed out")
}

func auditPool(t *testing.T) *pgxpool.Pool {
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

func auditID(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 36)
	pos := 0
	for i, b := range raw {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out[pos] = '-'
			pos++
		}
		out[pos] = hexdigits[b>>4]
		out[pos+1] = hexdigits[b&0x0f]
		pos += 2
	}
	return string(out)
}

func auditGit(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=selene", "GIT_AUTHOR_EMAIL=selene@localhost", "GIT_COMMITTER_NAME=selene", "GIT_COMMITTER_EMAIL=selene@localhost")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %s", err, out)
	}
}

func auditCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "origin.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"origin.test"}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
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
