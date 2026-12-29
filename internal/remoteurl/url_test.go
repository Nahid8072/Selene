package remoteurl

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckRegistryAndNormalization(t *testing.T) {
	registry := []string{
		"https://github.com/facebook/react.git",
		"https://github.com/kubernetes/kubernetes.git",
		"https://github.com/torvalds/linux.git",
		"https://github.com/microsoft/vscode.git",
	}
	for _, raw := range registry {
		got, err := Check(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if got.Sanitized != raw || got.HostIsIP {
			t.Fatalf("%s -> %#v", raw, got)
		}
	}

	same := [][2]string{
		{"HTTPS://GitHub.COM/facebook/React.git", "https://github.com/facebook/React.git"},
		{"https://example.com:443/repo.git", "https://example.com/repo.git"},
		{"https://example.com:443/repo.git#notes", "https://example.com/repo.git"},
		{"https://[::ffff:8.8.8.8]/repo.git", "https://8.8.8.8/repo.git"},
		{"https://[2001:4860:4860:0:0:0:0:8888]/repo.git", "https://[2001:4860:4860::8888]/repo.git"},
	}
	for _, pair := range same {
		got, err := Check(pair[0])
		if err != nil {
			t.Fatalf("%s: %v", pair[0], err)
		}
		if got.Sanitized != pair[1] {
			t.Fatalf("%s sanitized %s, want %s", pair[0], got.Sanitized, pair[1])
		}
	}

	different := [][2]string{
		{"https://example.com/repo.git/", "https://example.com/repo.git"},
		{"https://example.com/Repo.git", "https://example.com/repo.git"},
		{"https://example.com:8443/repo.git", "https://example.com/repo.git"},
	}
	for _, pair := range different {
		left, err := Check(pair[0])
		if err != nil {
			t.Fatalf("%s: %v", pair[0], err)
		}
		right, err := Check(pair[1])
		if err != nil {
			t.Fatalf("%s: %v", pair[1], err)
		}
		if left.Sanitized == right.Sanitized {
			t.Fatalf("%s and %s both sanitized to %s", pair[0], pair[1], left.Sanitized)
		}
	}

	kept, err := Check("https://example.com:8443/repo.git")
	if err != nil || kept.Sanitized != "https://example.com:8443/repo.git" {
		t.Fatalf("port kept: %#v %v", kept, err)
	}
	ip, err := Check("https://8.8.8.8/repo.git")
	if err != nil || !ip.HostIsIP || ip.Sanitized != "https://8.8.8.8/repo.git" {
		t.Fatalf("public ipv4: %#v %v", ip, err)
	}
	v6, err := Check("https://[2001:4860:4860::8888]/repo.git")
	if err != nil || !v6.HostIsIP || v6.Sanitized != "https://[2001:4860:4860::8888]/repo.git" {
		t.Fatalf("public ipv6: %#v %v", v6, err)
	}
	name, err := Check("https://localhost/repo.git")
	if err != nil || name.HostIsIP {
		t.Fatalf("unresolved name must stay syntactic: %#v %v", name, err)
	}
}

func TestInvalidURLs(t *testing.T) {
	secret := "super-secret-token"
	cases := []struct {
		raw  string
		code string
	}{
		{raw: "https://user:password@github.com/repo.git", code: CredentialsNotAccepted},
		{raw: "https://" + secret + "@github.com/facebook/react.git", code: CredentialsNotAccepted},
		{raw: "https://@github.com/repo.git", code: CredentialsNotAccepted},
		{raw: "http://token@127.0.0.1/repo.git", code: CredentialsNotAccepted},
		{raw: "ssh://git@github.com/repo.git", code: CredentialsNotAccepted},
		{raw: "ssh://github.com/repo.git", code: UnsupportedScheme},
		{raw: "git://github.com/repo.git", code: UnsupportedScheme},
		{raw: "http://github.com/facebook/react.git", code: UnsupportedScheme},
		{raw: "file:///tmp/fixture.git", code: UnsupportedScheme},
		{raw: "github.com/facebook/react.git", code: InvalidRemoteURL},
		{raw: "%", code: InvalidRemoteURL},
		{raw: ":", code: InvalidRemoteURL},
		{raw: "https://example.com:abc/repo.git", code: InvalidRemoteURL},
		{raw: "https://example.com:-1/repo.git", code: InvalidRemoteURL},
		{raw: "https://example.com:0/repo.git", code: InvalidRemoteURL},
		{raw: "https://example.com:65536/repo.git", code: InvalidRemoteURL},
		{raw: "https:///repo.git", code: InvalidRemoteURL},
		{raw: "https://github.com/repo.git?" + "token=" + secret, code: InvalidRemoteURL},
		{raw: "https://github.com/repo.git?", code: InvalidRemoteURL},
		{raw: "https://127.0.0.1/repo.git", code: RemoteAddressRejected},
		{raw: "https://127.0.0.2/repo.git", code: RemoteAddressRejected},
		{raw: "https://[::1]/repo.git", code: RemoteAddressRejected},
		{raw: "https://10.1.2.3/repo.git", code: RemoteAddressRejected},
		{raw: "https://172.16.0.1/repo.git", code: RemoteAddressRejected},
		{raw: "https://192.168.0.1/repo.git", code: RemoteAddressRejected},
		{raw: "https://[fc00::1]/repo.git", code: RemoteAddressRejected},
		{raw: "https://169.254.1.1/repo.git", code: RemoteAddressRejected},
		{raw: "https://169.254.169.254/latest/meta-data", code: RemoteAddressRejected},
		{raw: "https://[fd00:ec2::254]/", code: RemoteAddressRejected},
		{raw: "https://[fe80::1]/repo.git", code: RemoteAddressRejected},
		{raw: "https://224.0.0.1/repo.git", code: RemoteAddressRejected},
		{raw: "https://[ff02::1]/repo.git", code: RemoteAddressRejected},
		{raw: "https://[::ffff:10.1.2.3]/repo.git", code: RemoteAddressRejected},
		{raw: "https://[::ffff:169.254.169.254]/repo.git", code: RemoteAddressRejected},
		{raw: "https://0.0.0.0/repo.git", code: RemoteAddressRejected},
		{raw: "https://[::]/repo.git", code: RemoteAddressRejected},
		{raw: "https://127.0.0.1/repo.git?x=1", code: RemoteAddressRejected},
	}
	for _, tc := range cases {
		_, err := Check(tc.raw)
		if err == nil || err.Error() != tc.code {
			t.Fatalf("%s err = %v, want %s", tc.raw, err, tc.code)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "://") {
			t.Fatalf("error leaked input: %s", err)
		}
	}
}

func TestRedirects(t *testing.T) {
	hops := []string{
		"https://example.com/1",
		"https://example.com/2",
		"https://example.com/3",
		"https://example.com/4",
		"https://example.com/5",
	}
	got, err := Follow("https://example.com/start", hops)
	if err != nil || got.Sanitized != "https://example.com/5" {
		t.Fatalf("five hops: %#v %v", got, err)
	}

	secret := "not-a-real-token"
	sixth := append(hops, "https://user:"+secret+"@example.com/6")
	_, err = Follow("https://example.com/start", sixth)
	if err == nil || err.Error() != RedirectLimitExceeded {
		t.Fatalf("sixth err = %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatal("sixth hop was inspected")
	}

	_, err = Follow("https://example.com/start", []string{"https://127.0.0.1/repo.git"})
	if err == nil || err.Error() != RemoteAddressRejected {
		t.Fatalf("bad hop err = %v", err)
	}
	_, err = Follow("https://user@example.com/start", hops)
	if err == nil || err.Error() != CredentialsNotAccepted {
		t.Fatalf("initial err = %v", err)
	}
	_, err = Follow("http://127.0.0.1:18080/repo.git", nil)
	if err == nil || err.Error() != UnsupportedScheme {
		t.Fatalf("production redirect origin err = %v", err)
	}
	_, err = Follow("https://example.com/start", []string{"file:///tmp/fixture.git"})
	if err == nil || err.Error() != UnsupportedScheme {
		t.Fatalf("production redirect file err = %v", err)
	}
}

func TestInjectedExceptions(t *testing.T) {
	_, err := Check("http://127.0.0.1:18080/repo.git")
	if err == nil || err.Error() != UnsupportedScheme {
		t.Fatalf("production http origin err = %v", err)
	}
	_, err = Check("file:///tmp/fixture.git")
	if err == nil || err.Error() != UnsupportedScheme {
		t.Fatalf("production file err = %v", err)
	}

	root := t.TempDir()
	inside := filepath.Join(root, "repo.git")
	got, err := validateForTest(fileURL(inside), root, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.Sanitized, "file://") || strings.Contains(got.Sanitized, "repo.git") == false {
		t.Fatalf("file sanitized = %s", got.Sanitized)
	}

	outside := filepath.Join(t.TempDir(), "outside.git")
	_, err = validateForTest(fileURL(outside), root, true)
	if err == nil || err.Error() != UnsupportedScheme {
		t.Fatalf("outside file err = %v", err)
	}

	marker := filepath.Join(t.TempDir(), "outside-marker")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.git")
	if err := os.Symlink(marker, link); err != nil {
		if os.IsPermission(err) || strings.Contains(err.Error(), "privilege") {
			t.Skip("symlink is not permitted for this process")
		}
		t.Fatal(err)
	}
	_, err = validateForTest(fileURL(link), root, true)
	if err == nil || err.Error() != UnsupportedScheme {
		t.Fatalf("symlink file err = %v", err)
	}
	if strings.Contains(err.Error(), "outside-marker") {
		t.Fatal("error contains the symlink target")
	}

	origin, err := validateForTest("HTTP://127.0.0.1:18080/repo.git", "", true)
	if err != nil || origin.Sanitized != "http://127.0.0.1:18080/repo.git" {
		t.Fatalf("test origin: %#v %v", origin, err)
	}
	for _, raw := range []string{
		"http://127.0.0.1:18081/repo.git",
		"http://localhost:18080/repo.git",
		"http://127.0.0.1/repo.git",
		"ssh://github.com/repo.git",
		"git://github.com/repo.git",
		"http://127.0.0.1:18080/repo.git?x=1",
	} {
		_, err := validateForTest(raw, root, true)
		if err == nil {
			t.Fatalf("%s was accepted under test options", raw)
		}
	}
	_, err = validateForTest("http://user:pw@127.0.0.1:18080/repo.git", "", true)
	if err == nil || err.Error() != CredentialsNotAccepted {
		t.Fatalf("test origin userinfo err = %v", err)
	}
}

func TestFirstMatch(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		code string
	}{
		{name: "query plus userinfo", raw: "https://user:token@example.com/repo.git?x=1", code: CredentialsNotAccepted},
		{name: "bare query plus empty userinfo", raw: "https://@example.com/repo.git?", code: CredentialsNotAccepted},
		{name: "query plus prohibited IP", raw: "https://10.1.2.3/repo.git?x=1", code: RemoteAddressRejected},
		{name: "bare query plus loopback", raw: "https://127.0.0.1/repo.git?", code: RemoteAddressRejected},
		{name: "invalid port plus userinfo", raw: "https://user@example.com:65536/repo.git", code: CredentialsNotAccepted},
		{name: "port zero plus userinfo", raw: "https://user@example.com:0/repo.git", code: CredentialsNotAccepted},
		{name: "invalid port plus unsupported scheme", raw: "http://example.com:65536/repo.git", code: UnsupportedScheme},
		{name: "port zero plus git scheme", raw: "git://example.com:0/repo.git", code: UnsupportedScheme},
		{name: "userinfo plus unsupported scheme", raw: "ssh://git@github.com/repo.git", code: CredentialsNotAccepted},
		{name: "empty userinfo plus http", raw: "http://@example.com/repo.git", code: CredentialsNotAccepted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Check(tc.raw)
			if err == nil || err.Error() != tc.code {
				t.Fatalf("%s err = %v, want %s", tc.raw, err, tc.code)
			}
			if strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "://") || strings.Contains(err.Error(), "example.com") {
				t.Fatalf("error leaked input: %s", err)
			}
		})
	}
}

func TestIPv6ZoneLiteral(t *testing.T) {
	if net.ParseIP("fe80::1%eth0") != nil {
		t.Fatal("net.ParseIP accepted a zone suffix; this test no longer shows the bypass")
	}
	cases := []struct {
		raw  string
		code string
	}{
		{raw: "https://[fe80::1%25eth0]/repo.git", code: RemoteAddressRejected},
		{raw: "https://[fe80::1%25lo]/repo.git", code: RemoteAddressRejected},
		{raw: "https://[fe80::1%25eth0]:443/repo.git", code: RemoteAddressRejected},
		{raw: "https://[fe80::1%25eth0]/repo.git?x=1", code: RemoteAddressRejected},
		{raw: "https://[fe80::1]/repo.git", code: RemoteAddressRejected},
		{raw: "https://[2001:4860:4860::8888%25eth0]/repo.git", code: InvalidRemoteURL},
	}
	for _, tc := range cases {
		got, err := Check(tc.raw)
		if err == nil || err.Error() != tc.code {
			t.Fatalf("%s result = %#v err = %v, want %s", tc.raw, got, err, tc.code)
		}
		if strings.Contains(err.Error(), "eth0") || strings.Contains(err.Error(), "fe80") || strings.Contains(err.Error(), "://") {
			t.Fatalf("error leaked the literal: %s", err)
		}
	}

	mapped, err := Check("https://[::ffff:8.8.8.8]/repo.git")
	if err != nil || !mapped.HostIsIP || mapped.Sanitized != "https://8.8.8.8/repo.git" {
		t.Fatalf("mapped ipv4: %#v %v", mapped, err)
	}
	if _, err = Check("https://[::ffff:10.1.2.3]/repo.git"); err == nil || err.Error() != RemoteAddressRejected {
		t.Fatalf("mapped private: %v", err)
	}
}

func validateForTest(raw, fixtureRoot string, allowTestHTTPOrigin bool) (Result, error) {
	return validate(raw, options{
		fixtureRoot:         fixtureRoot,
		allowTestHTTPOrigin: allowTestHTTPOrigin,
	})
}

func fileURL(path string) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return "file://" + slash
}
