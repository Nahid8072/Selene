package gittransport

import (
	"bytes"
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestGitHTTPBackendAcceptsBothBodies(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	git := exec.Command("git", "version")
	out, err := git.Output()
	if err != nil || !strings.Contains(string(out), "git version 2.43.0") {
		t.Skipf("need Git 2.43.0, have %q", out)
	}
	root := t.TempDir()
	src := filepath.Join(root, "src")
	repo := filepath.Join(root, "repo.git")
	run(t, root, "git", "init", "-q", "-b", "main", src)
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("one\n"), 0o644)
	run(t, src, "git", "add", "a.txt")
	run(t, src, "git", "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "one")
	run(t, root, "git", "clone", "-q", "--bare", src, repo)
	cert, pool := testCert(t, "origin.test")
	var posts [][]byte
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			buf := new(bytes.Buffer)
			_, _ = buf.ReadFrom(r.Body)
			posts = append(posts, buf.Bytes())
		}
		cmd := exec.Command("git", "http-backend")
		cmd.Env = append(os.Environ(),
			"GIT_PROJECT_ROOT="+root,
			"GIT_HTTP_EXPORT_ALL=1",
			"REQUEST_METHOD="+r.Method,
			"PATH_INFO="+r.URL.Path,
			"QUERY_STRING="+r.URL.RawQuery,
			"GIT_PROTOCOL="+r.Header.Get("Git-Protocol"),
		)
		if r.Method == http.MethodPost {
			body := posts[len(posts)-1]
			cmd.Env = append(cmd.Env, "CONTENT_TYPE="+r.Header.Get("Content-Type"), "CONTENT_LENGTH="+strconv.Itoa(len(body)))
			cmd.Stdin = bytes.NewReader(body)
		}
		raw, err := cmd.Output()
		if err != nil {
			http.Error(w, "backend", http.StatusBadGateway)
			return
		}
		head, body, _ := bytes.Cut(raw, []byte("\r\n\r\n"))
		status := http.StatusOK
		for _, line := range bytes.Split(head, []byte("\r\n")) {
			if bytes.HasPrefix(bytes.ToLower(line), []byte("content-type:")) {
				w.Header().Set("Content-Type", strings.TrimSpace(string(line[len("content-type:"):])))
			}
			if bytes.HasPrefix(bytes.ToLower(line), []byte("status:")) {
				status = http.StatusBadGateway
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	client := testClient(pool, srv)
	session, err := client.Discover(context.Background(), "https://origin.test/repo.git")
	if err != nil {
		t.Fatal(err)
	}
	var pack bytes.Buffer
	if err := session.Upload(context.Background(), nil, &pack); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(pack.Bytes(), []byte("PACK")) {
		t.Fatal("initial response has no pack")
	}
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("one\ntwo\n"), 0o644)
	run(t, src, "git", "add", "a.txt")
	run(t, src, "git", "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "two")
	run(t, root, "git", "--git-dir", repo, "fetch", "-q", src, "main:main")
	out, revErr := exec.Command("git", "--git-dir", repo, "rev-parse", "main~1").Output()
	if revErr != nil {
		t.Fatal(revErr)
	}
	old := strings.TrimSpace(string(out))
	session, err = client.Discover(context.Background(), "https://origin.test/repo.git")
	if err != nil {
		t.Fatal(err)
	}
	pack.Reset()
	if err := session.Upload(context.Background(), []string{old}, &pack); err != nil {
		t.Fatal(err)
	}
	if len(posts) < 2 {
		t.Fatalf("posts = %d", len(posts))
	}
	assertFraming(t, posts[0], false)
	assertFraming(t, posts[1], true)
	if !bytes.Contains(pack.Bytes(), []byte("PACK")) {
		t.Fatal("incremental response has no pack")
	}
}

func assertFraming(t *testing.T, body []byte, incremental bool) {
	t.Helper()
	text := string(body)
	flush := strings.Index(text, "0000")
	done := strings.Index(text, "0009done\n")
	have := strings.Index(text, "have ")
	if flush < 0 || done < flush {
		t.Fatalf("body = %q", text)
	}
	if incremental {
		if have < flush || done < have {
			t.Fatalf("incremental = %q", text)
		}
	} else if have >= 0 {
		t.Fatalf("initial contained have: %q", text)
	}
}

func run(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=selene", "GIT_AUTHOR_EMAIL=selene@localhost", "GIT_COMMITTER_NAME=selene", "GIT_COMMITTER_EMAIL=selene@localhost")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}
