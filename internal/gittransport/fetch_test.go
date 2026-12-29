package gittransport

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
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDiscoverRejectsQueryAndPrivateDNS(t *testing.T) {
	dials := 0
	c := &Client{Lookup: func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.1.2.3")}, nil
	}, Dial: func(context.Context, string, string) (net.Conn, error) {
		dials++
		return nil, fail(UpstreamUnavailable)
	}}
	if _, err := c.Discover(context.Background(), "https://example.com/repo.git?x=1"); err == nil || CodeOf(err) != InvalidRemoteURL {
		t.Fatalf("query = %v", err)
	}
	if _, err := c.Discover(context.Background(), "https://example.com/repo.git"); err == nil || CodeOf(err) != RemoteAddressRejected {
		t.Fatalf("private = %v", err)
	}
	if dials != 0 {
		t.Fatalf("dials = %d", dials)
	}
}

func TestMixedDNSDoesNotDial(t *testing.T) {
	dials := 0
	c := &Client{Lookup: func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10"), net.ParseIP("10.0.0.1")}, nil
	}, Dial: func(context.Context, string, string) (net.Conn, error) {
		dials++
		return nil, fail(UpstreamUnavailable)
	}}
	if _, err := c.Discover(context.Background(), "https://example.com/repo.git"); err == nil || CodeOf(err) != RemoteAddressRejected {
		t.Fatalf("mixed = %v", err)
	}
	if dials != 0 {
		t.Fatal("mixed answer dialed")
	}
}

func TestVersionHEADAndCapabilities(t *testing.T) {
	cert, pool := testCert(t, "origin.test")
	var sni string
	var post []byte
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			sni = r.TLS.ServerName
		}
		if r.Method == http.MethodPost {
			buf := new(bytes.Buffer)
			_, _ = buf.ReadFrom(r.Body)
			post = append([]byte(nil), buf.Bytes()...)
			w.Header().Set("Content-Type", resultType)
			_, _ = w.Write([]byte("0008NAK\n0009\x01PACK"))
			return
		}
		w.Header().Set("Content-Type", discoveryType)
		_, _ = w.Write(advertisement(true))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	session, err := testClient(pool, srv).Discover(context.Background(), "https://origin.test/repo.git")
	if err != nil {
		t.Fatal(err)
	}
	if session.Advertisement().Head == "" || session.Advertisement().Refs[0].Name != "refs/heads/main" {
		t.Fatalf("adv = %#v", session.Advertisement())
	}
	if sni != "origin.test" {
		t.Fatalf("sni = %q", sni)
	}
	if err := session.Upload(context.Background(), nil, ioDiscard{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(post, []byte("0000")) || !bytes.Contains(post, []byte("0009done\n")) || bytes.Contains(post, []byte("include-tag")) || bytes.Contains(post, []byte("agent=")) {
		t.Fatalf("post = %q", post)
	}
}

func TestRedirectBudgetIsSharedAcrossGetAndPost(t *testing.T) {
	cert, pool := testCert(t, "origin.test")
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/repo.git/info/refs":
			http.Redirect(w, r, "https://origin.test/repo.git/g1/info/refs?service=git-upload-pack", http.StatusFound)
		case "/repo.git/g1/info/refs":
			http.Redirect(w, r, "https://origin.test/repo.git/g2/info/refs?service=git-upload-pack", http.StatusFound)
		case "/repo.git/g2/info/refs":
			http.Redirect(w, r, "https://origin.test/repo.git/g3/info/refs?service=git-upload-pack", http.StatusFound)
		case "/repo.git/g3/info/refs":
			w.Header().Set("Content-Type", discoveryType)
			_, _ = w.Write(advertisement(true))
		case "/repo.git/g3/git-upload-pack":
			http.Redirect(w, r, "https://origin.test/repo.git/p1/git-upload-pack", http.StatusTemporaryRedirect)
		case "/repo.git/p1/git-upload-pack":
			http.Redirect(w, r, "https://origin.test/repo.git/p2/git-upload-pack", http.StatusTemporaryRedirect)
		case "/repo.git/p2/git-upload-pack":
			http.Redirect(w, r, "https://origin.test/repo.git/p3/git-upload-pack", http.StatusTemporaryRedirect)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	client := testClient(pool, srv)
	session, err := client.Discover(context.Background(), "https://origin.test/repo.git")
	if err != nil {
		t.Fatal(err)
	}
	if session.redirects != 3 {
		t.Fatalf("discovery redirects = %d", session.redirects)
	}
	err = session.Upload(context.Background(), nil, ioDiscard{})
	if err == nil || CodeOf(err) != RedirectLimitExceeded {
		t.Fatalf("upload err = %v", err)
	}
	for _, path := range paths {
		if strings.Contains(path, "/p3/") {
			t.Fatalf("sixth redirect destination was dialed: %v", paths)
		}
	}
	joined := strings.Join(paths, " ")
	for _, want := range []string{"/repo.git/info/refs", "/repo.git/g1/info/refs", "/repo.git/g2/info/refs", "/repo.git/g3/info/refs", "/repo.git/g3/git-upload-pack", "/repo.git/p1/git-upload-pack", "/repo.git/p2/git-upload-pack"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in %v", want, paths)
		}
	}
}

func TestSixthRedirectIsNotDialed(t *testing.T) {
	cert, pool := testCert(t, "origin.test")
	var paths []string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		n := len(paths)
		if n > 6 {
			t.Errorf("followed a sixth redirect to %s", r.URL.Path)
			return
		}
		http.Redirect(w, r, "https://origin.test/repo.git/hop/"+string(rune('0'+n))+"/info/refs?service=git-upload-pack", http.StatusFound)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	_, err := testClient(pool, srv).Discover(context.Background(), "https://origin.test/repo.git")
	if err == nil || CodeOf(err) != RedirectLimitExceeded {
		t.Fatalf("err = %v", err)
	}
	if len(paths) != 6 {
		t.Fatalf("requests = %#v", paths)
	}
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }

func testClient(pool *x509.CertPool, srv *httptest.Server) *Client {
	return &Client{
		Roots: pool,
		Lookup: func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("192.0.2.10")}, nil
		},
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if !strings.HasPrefix(address, "192.0.2.10:") {
				return nil, fail(RemoteAddressRejected)
			}
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
}

func advertisement(withHead bool) []byte {
	var b bytes.Buffer
	write := func(s string) { _, _ = b.WriteString(s) }
	oid := "0123456789abcdef0123456789abcdef01234567"
	write("001e# service=git-upload-pack\n")
	write("0000")
	write("000eversion 1\n")
	if withHead {
		line := oid + " HEAD\x00side-band-64k ofs-delta thin-pack\n"
		write(pktLen(line))
	}
	line := oid + " refs/heads/main\n"
	if !withHead {
		line = oid + " refs/heads/main\x00side-band-64k ofs-delta thin-pack\n"
	}
	write(pktLen(line))
	write("0000")
	return b.Bytes()
}

func pktLen(s string) string {
	n := len(s) + 4
	hex := "0123456789abcdef"
	return string([]byte{hex[(n>>12)&0xf], hex[(n>>8)&0xf], hex[(n>>4)&0xf], hex[n&0xf]}) + s
}

func testCert(t *testing.T, host string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{host},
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
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return pair, pool
}
