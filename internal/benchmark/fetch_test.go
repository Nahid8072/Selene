package benchmark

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

	"selene/internal/gittransport"
)

func TestPinnedFetchDoesNotNeedTheOtherRef(t *testing.T) {
	if out, err := exec.Command("git", "version").Output(); err != nil || !strings.Contains(string(out), "git version 2.43.0") {
		t.Skip("Git 2.43.0 is required")
	}
	root := t.TempDir()
	src := filepath.Join(root, "src")
	bare := filepath.Join(root, "origin.git")
	gitc(t, root, "init", "-q", "-b", "main", src)
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("pin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, src, "add", "a.txt")
	gitc(t, src, "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "one")
	pin := strings.TrimSpace(string(gitOut(t, src, "rev-parse", "HEAD")))
	if err := os.WriteFile(filepath.Join(src, "b.txt"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, src, "checkout", "-q", "-b", "other")
	gitc(t, src, "add", "b.txt")
	gitc(t, src, "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "two")
	gitc(t, root, "clone", "-q", "--bare", src, bare)
	cert, roots := testCert(t)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	client := &gittransport.Client{Lookup: func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10")}, nil
	}, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		if !strings.HasPrefix(address, "192.0.2.10:") {
			t.Fatalf("dialed %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}, Roots: roots}
	session, err := client.Discover(context.Background(), "https://origin.test/origin.git")
	if err != nil {
		t.Fatal(err)
	}
	var pack bytes.Buffer
	if err := session.UploadPinned(context.Background(), pin, &pack); err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(root, "cold.git")
	if err := fetchPack(context.Background(), mirror, &pack); err != nil {
		t.Fatal(err)
	}
	if !commitExists(context.Background(), mirror, pin) {
		t.Fatal("pinned commit missing")
	}
	if commitExists(context.Background(), mirror, strings.TrimSpace(string(gitOut(t, src, "rev-parse", "refs/heads/other")))) {
		t.Fatal("other branch was fetched")
	}
}

func fetchPack(ctx context.Context, mirror string, pack *bytes.Buffer) error {
	if err := os.MkdirAll(filepath.Dir(mirror), 0o750); err != nil {
		return err
	}
	if err := exec.CommandContext(ctx, "git", "init", "--bare", "-q", mirror).Run(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "git", "--git-dir", mirror, "index-pack", "--stdin", "--fix-thin", "--strict")
	cmd.Stdin = bytes.NewReader(pack.Bytes())
	return cmd.Run()
}

func gitc(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitIsolated()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func gitOut(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitIsolated()
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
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
