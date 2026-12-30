package register

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestD44Precedence(t *testing.T) {
	data := t.TempDir()
	lookups := 0
	svc := &Service{
		DataDir: data,
		Lookup: func(context.Context, string) ([]net.IP, error) {
			lookups++
			return []net.IP{net.ParseIP("8.8.8.8")}, nil
		},
	}
	secret := "super-secret-token"
	cases := []struct {
		name string
		body string
		code string
	}{
		{name: "empty", body: "", code: InvalidRequestBody},
		{name: "whitespace", body: " \n\t", code: InvalidRequestBody},
		{name: "malformed", body: "{", code: InvalidRequestBody},
		{name: "null", body: "null", code: InvalidRequestBody},
		{name: "array", body: "[]", code: InvalidRequestBody},
		{name: "string", body: `"name"`, code: InvalidRequestBody},
		{name: "duplicate and credential", body: `{"name":"A","name":"B","access_token":"` + secret + `"}`, code: InvalidRequestBody},
		{name: "trailing value", body: `{"name":"A"}{}`, code: InvalidRequestBody},
		{name: "credential before unknown", body: `{"access_token":"` + secret + `","Name":"A","name":"A","remote_url":"https://example.com/a.git","default_branch":"main"}`, code: CredentialsNotAccepted},
		{name: "credential key", body: `{"credential":"x","name":"A","remote_url":"https://example.com/a.git","default_branch":"main"}`, code: CredentialsNotAccepted},
		{name: "authorization key", body: `{"authorization":"x","name":"A","remote_url":"https://example.com/a.git","default_branch":"main"}`, code: CredentialsNotAccepted},
		{name: "unknown before type", body: `{"id":"client","name":1}`, code: UnknownField},
		{name: "case variant", body: `{"Name":"A","name":"A","remote_url":"https://example.com/a.git","default_branch":"main"}`, code: UnknownField},
		{name: "wrong type before provider", body: `{"name":1,"provider":"nope","remote_url":"https://example.com/a.git","default_branch":"main"}`, code: InvalidRequestBody},
		{name: "provider null", body: `{"name":"A","provider":null,"remote_url":"https://example.com/a.git","default_branch":"main"}`, code: InvalidRequestBody},
		{name: "remote null", body: `{"name":"A","remote_url":null,"default_branch":"main"}`, code: InvalidRequestBody},
		{name: "unsupported provider", body: `{"name":"A","provider":"GitHub","remote_url":"http://example.com/a.git","default_branch":"foo..bar"}`, code: InvalidProvider},
		{name: "name before branch", body: `{"name":"  \n","default_branch":"foo..bar","remote_url":"http://example.com/a.git"}`, code: InvalidRepositoryName},
		{name: "name before url", body: `{"name":"","default_branch":"main","remote_url":"http://example.com/a.git"}`, code: InvalidRepositoryName},
		{name: "control in name", body: `{"name":"bad\u0001name","default_branch":"main","remote_url":"https://example.com/a.git"}`, code: InvalidRepositoryName},
		{name: "branch before url", body: `{"name":"React","default_branch":"foo..bar","remote_url":"http://user:` + secret + `@example.com/a.git"}`, code: InvalidDefaultBranch},
		{name: "missing branch", body: `{"name":"React","remote_url":"https://example.com/a.git"}`, code: InvalidDefaultBranch},
		{name: "userinfo", body: `{"name":"React","default_branch":"main","remote_url":"https://user:` + secret + `@example.com/a.git"}`, code: CredentialsNotAccepted},
		{name: "query", body: `{"name":"React","default_branch":"main","remote_url":"https://example.com/a.git?x=1"}`, code: InvalidRemoteURLCode()},
		{name: "file url", body: `{"name":"React","default_branch":"main","remote_url":"file:///tmp/repo.git"}`, code: "unsupported_scheme"},
		{name: "test origin", body: `{"name":"React","default_branch":"main","remote_url":"http://127.0.0.1:18080/repo.git"}`, code: "unsupported_scheme"},
		{name: "prohibited literal", body: `{"name":"React","default_branch":"main","remote_url":"https://127.0.0.1/repo.git"}`, code: "remote_address_rejected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := lookups
			_, err := svc.Create(context.Background(), "corr-1", []byte(tc.body))
			if err == nil || err.Code != tc.code {
				t.Fatalf("err = %#v, want %s", err, tc.code)
			}
			if lookups != before {
				t.Fatal("DNS ran before an earlier failure")
			}
			if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "://") {
				t.Fatalf("error leaked input: %s", err)
			}
		})
	}
}

func InvalidRemoteURLCode() string { return "invalid_remote_url" }

func TestNameAndBranch(t *testing.T) {
	got, err := normalizeName(" \u00a0café\u00a0 ")
	if err != nil || got != "café" {
		t.Fatalf("trim = %q %v", got, err)
	}
	long := strings.Repeat("é", 128)
	if _, err := normalizeName(long); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeName(long + "x"); err == nil || err.Code != InvalidRepositoryName {
		t.Fatalf("length err = %v", err)
	}
	if _, err := normalizeName("keep-Ü"); err != nil {
		t.Fatal(err)
	}

	if err := checkBranch(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	if err := checkBranch(context.Background(), "feature/one"); err != nil {
		t.Fatal(err)
	}
	if err := checkBranch(context.Background(), strings.Repeat("a", 300)); err != nil {
		t.Fatalf("long branch rejected: %v", err)
	}
	for _, name := range []string{"", "foo..bar", "-main", "HEAD", "foo.lock", "has space", "@{-1}"} {
		if err := checkBranch(context.Background(), name); err == nil || err.Code != InvalidDefaultBranch {
			t.Fatalf("%q err = %v", name, err)
		}
	}
}

func TestDNS(t *testing.T) {
	data := t.TempDir()
	calls := 0
	svc := &Service{DataDir: data}
	body := []byte(`{"name":"React","default_branch":"main","remote_url":"https://example.com/react.git"}`)
	svc.Lookup = func(ctx context.Context, host string) ([]net.IP, error) {
		calls++
		if host != "example.com" {
			t.Fatalf("host = %s", host)
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 5*time.Second+time.Second {
			t.Fatalf("deadline = %s ok=%v", time.Until(deadline), ok)
		}
		return []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("2001:4860:4860::8888")}, nil
	}
	if _, err := svc.Create(context.Background(), "c", body); err == nil || err.Code != NotPersisted {
		t.Fatalf("safe dns err = %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
	if _, err := svc.Create(context.Background(), "c", body); err == nil || err.Code != NotPersisted || calls != 2 {
		t.Fatalf("second call cached or changed code: calls=%d err=%v", calls, err)
	}

	parent, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	svc.Lookup = func(ctx context.Context, host string) ([]net.IP, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 5*time.Second+time.Second {
			t.Fatalf("parent deadline was not capped: %s", time.Until(deadline))
		}
		return []net.IP{net.ParseIP("8.8.8.8")}, nil
	}
	if _, err := svc.Create(parent, "c", body); err == nil || err.Code != NotPersisted {
		t.Fatalf("capped err = %v", err)
	}

	cases := []struct {
		name   string
		lookup Lookup
		code   string
	}{
		{name: "mixed", lookup: func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("10.0.0.1")}, nil
		}, code: "remote_address_rejected"},
		{name: "mapped", lookup: func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("::ffff:10.1.2.3")}, nil
		}, code: "remote_address_rejected"},
		{name: "nxdomain", lookup: func(context.Context, string) ([]net.IP, error) {
			return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
		}, code: RemoteUnresolvable},
		{name: "empty", lookup: func(context.Context, string) ([]net.IP, error) {
			return nil, nil
		}, code: RemoteUnresolvable},
		{name: "temporary", lookup: func(context.Context, string) ([]net.IP, error) {
			return nil, &net.DNSError{Err: "temporary", IsTemporary: true}
		}, code: DNSResolutionFailed},
		{name: "timeout", lookup: func(ctx context.Context, host string) ([]net.IP, error) {
			return nil, &net.DNSError{Err: "timeout", IsTimeout: true, IsNotFound: true}
		}, code: DNSResolutionFailed},
		{name: "not found and temporary", lookup: func(context.Context, string) ([]net.IP, error) {
			return nil, &net.DNSError{Err: "temporary not found", IsNotFound: true, IsTemporary: true}
		}, code: DNSResolutionFailed},
		{name: "nil lookup", lookup: nil, code: DNSResolutionFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc.Lookup = tc.lookup
			before := calls
			_, err := svc.Create(context.Background(), "c", body)
			if err == nil || err.Code != tc.code {
				t.Fatalf("err = %v, want %s", err, tc.code)
			}
			if tc.lookup == nil && calls != before {
				t.Fatal("nil lookup was invoked")
			}
		})
	}

	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	svc.CheckBranch = func(context.Context, string) *Error { return nil }
	svc.Lookup = func(ctx context.Context, host string) ([]net.IP, error) {
		return nil, ctx.Err()
	}
	if _, err := svc.Create(canceled, "c", body); err == nil || err.Code != DNSResolutionFailed {
		t.Fatalf("cancel err = %v", err)
	}

	ipBody := []byte(`{"name":"React","default_branch":"main","remote_url":"https://8.8.8.8/react.git"}`)
	called := false
	svc.Lookup = func(context.Context, string) ([]net.IP, error) {
		called = true
		return nil, &net.DNSError{Err: "temporary", IsTemporary: true}
	}
	if _, err := svc.Create(context.Background(), "c", ipBody); err == nil || err.Code != NotPersisted || called {
		t.Fatalf("ip literal err = %v called=%v", err, called)
	}

	blocked := 0
	svc.Lookup = func(ctx context.Context, host string) ([]net.IP, error) {
		blocked++
		<-ctx.Done()
		return nil, ctx.Err()
	}
	short, stop := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer stop()
	if _, err := svc.Create(short, "c", body); err == nil || err.Code != DNSResolutionFailed || blocked != 1 {
		t.Fatalf("deadline err = %v calls=%d", err, blocked)
	}
}

func TestResolveHostDeadline(t *testing.T) {
	safe := func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("8.8.8.8")}, nil
	}
	if err := resolveHost(context.Background(), "example.com", safe); err != nil {
		t.Fatalf("success = %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := resolveHost(canceled, "example.com", safe); err == nil || err.Code != DNSResolutionFailed || err.Status != 503 {
		t.Fatalf("cancelled parent = %#v", err)
	}

	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	if err := resolveHost(expired, "example.com", safe); err == nil || err.Code != DNSResolutionFailed || err.Status != 503 {
		t.Fatalf("expired parent = %#v", err)
	}

	if err := resolveHost(context.Background(), "example.com", func(context.Context, string) ([]net.IP, error) {
		return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
	}); err == nil || err.Code != RemoteUnresolvable {
		t.Fatalf("nxdomain = %v", err)
	}
	if err := resolveHost(context.Background(), "example.com", func(ctx context.Context, host string) ([]net.IP, error) {
		return nil, &net.DNSError{Err: "timeout", IsTimeout: true}
	}); err == nil || err.Code != DNSResolutionFailed {
		t.Fatalf("timeout = %v", err)
	}
	if err := resolveHost(canceled, "example.com", func(context.Context, string) ([]net.IP, error) {
		return nil, context.Canceled
	}); err == nil || err.Code != DNSResolutionFailed {
		t.Fatalf("lookup cancellation = %v", err)
	}
}

func TestStorage(t *testing.T) {
	data := t.TempDir()
	id := "11111111-1111-4111-8111-111111111111"
	before := dirNames(t, data)
	path, err := mirrorPath(data, id)
	if err != nil {
		t.Fatal(err)
	}
	if dirNames(t, data) != before {
		t.Fatal("missing repos directory was created")
	}
	root, evalErr := filepath.EvalSymlinks(data)
	if evalErr != nil {
		t.Fatal(evalErr)
	}
	want := filepath.Join(root, "repos", id+".git")
	if path != want {
		t.Fatalf("path = %s", path)
	}
	if _, statErr := os.Stat(filepath.Join(root, "repos")); !os.IsNotExist(statErr) {
		t.Fatal("repos exists")
	}

	if _, err := mirrorPath("", id); err == nil || err.Code != StoragePathUnavailable {
		t.Fatalf("empty err = %v", err)
	}
	if _, err := mirrorPath("relative", id); err == nil || err.Code != StoragePathUnavailable {
		t.Fatalf("relative err = %v", err)
	}
	missing := filepath.Join(data, "missing")
	if _, err := mirrorPath(missing, id); err == nil || err.Code != StoragePathUnavailable {
		t.Fatalf("missing err = %v", err)
	}
	file := filepath.Join(data, "file")
	if writeErr := os.WriteFile(file, []byte("x"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, err := mirrorPath(file, id); err == nil || err.Code != StoragePathUnavailable {
		t.Fatalf("file root err = %v", err)
	}

	parent := t.TempDir()
	rootDir := filepath.Join(parent, "selene")
	evil := filepath.Join(parent, "selene-evil")
	if mkErr := os.Mkdir(rootDir, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	if mkErr := os.Mkdir(evil, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	if _, err := mirrorPath(rootDir, id); err != nil {
		t.Fatal(err)
	}
	if linkErr := os.Symlink(evil, filepath.Join(rootDir, "repos")); linkErr != nil {
		skipSymlink(t, linkErr)
	}
	if _, err := mirrorPath(rootDir, id); err == nil || err.Code != PathRejected || strings.Contains(err.Error(), "selene-evil") {
		t.Fatalf("repos symlink err = %v", err)
	}

	base := t.TempDir()
	repos := filepath.Join(base, "repos")
	if mkErr := os.Mkdir(repos, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if mkErr := os.Mkdir(outside, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	if linkErr := os.Symlink(outside, filepath.Join(repos, id+".git")); linkErr != nil {
		skipSymlink(t, linkErr)
	}
	if _, err := mirrorPath(base, id); err == nil || err.Code != PathRejected || strings.Contains(err.Error(), "outside") {
		t.Fatalf("leaf symlink err = %v", err)
	}
}

func TestProviderInference(t *testing.T) {
	if inferProvider("https://github.com/facebook/react.git") != "github" {
		t.Fatal("github")
	}
	if inferProvider("https://gitlab.com/group/repo.git") != "gitlab" {
		t.Fatal("gitlab")
	}
	if inferProvider("https://www.github.com/facebook/react.git") != "other" {
		t.Fatal("subdomain")
	}
	if inferProvider("https://github.com.evil.test/a.git") != "other" {
		t.Fatal("lookalike")
	}
	if inferProvider("https://8.8.8.8/a.git") != "other" {
		t.Fatal("literal")
	}
}

func TestMapConstraintName(t *testing.T) {
	other := mapDB(&pgconn.PgError{Code: "23505", ConstraintName: "repositories_pkey"})
	if other.Code != NotPersisted || other.Status != 500 {
		t.Fatalf("other unique = %#v", other)
	}
	dup := mapDB(&pgconn.PgError{Code: "23505", ConstraintName: "repositories_remote_url_key"})
	if dup.Code != RepositoryAlreadyRegistered || dup.Status != 409 {
		t.Fatalf("remote unique = %#v", dup)
	}
}

func dirNames(t *testing.T, dir string) string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(list))
	for _, entry := range list {
		names = append(names, entry.Name())
	}
	return strings.Join(names, ",")
}

func skipSymlink(t *testing.T, err error) {
	t.Helper()
	if os.IsPermission(err) || strings.Contains(err.Error(), "privilege") {
		t.Skip("symlink is not permitted for this process")
	}
	t.Fatal(err)
}
