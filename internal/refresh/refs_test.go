package refresh

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"selene/internal/gittransport"
)

func TestCompensateCreatedAndUpdatedRefs(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst.git")
	runGit(t, root, "git", "init", "-q", "-b", "main", src)
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("a\n"), 0o644)
	runGit(t, src, "git", "add", "a.txt")
	runGit(t, src, "git", "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "one")
	runGit(t, root, "git", "init", "-q", "--bare", dst)
	old := stringsTrim(t, runGitOut(t, src, "git", "rev-parse", "HEAD"))
	runGit(t, dst, "git", "--git-dir", dst, "fetch", "-q", src, "HEAD")
	if err := updateRefs(context.Background(), dst, []byte("start\x00create refs/heads/main\x00"+old+"\x00prepare\x00commit\x00")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("b\n"), 0o644)
	runGit(t, src, "git", "add", "a.txt")
	runGit(t, src, "git", "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "two")
	next := stringsTrim(t, runGitOut(t, src, "git", "rev-parse", "HEAD"))
	runGit(t, dst, "git", "--git-dir", dst, "fetch", "-q", src, "HEAD")
	adv := &gittransport.Advertisement{Refs: []gittransport.Ref{
		{Name: "refs/heads/main", ID: next},
		{Name: "refs/heads/feature", ID: next},
	}}
	saved, err := applyRefs(context.Background(), dst, adv)
	if err != nil {
		t.Fatal(err)
	}
	if err := compensate(context.Background(), dst, saved); err != nil {
		t.Fatal(err)
	}
	if got := stringsTrim(t, runGitOut(t, dst, "git", "--git-dir", dst, "rev-parse", "refs/heads/main")); got != old {
		t.Fatalf("main = %s, want %s", got, old)
	}
	if err := exec.Command("git", "--git-dir", dst, "rev-parse", "--verify", "--quiet", "refs/heads/feature").Run(); err == nil {
		t.Fatal("created ref survived compensation")
	}
	saved, err = applyRefs(context.Background(), dst, adv)
	if err != nil {
		t.Fatal(err)
	}
	saved[0].installed = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := compensate(context.Background(), dst, saved); err == nil {
		t.Fatal("bad guard succeeded")
	}
	if got := stringsTrim(t, runGitOut(t, dst, "git", "--git-dir", dst, "rev-parse", "refs/heads/main")); got != next {
		t.Fatalf("failed compensation moved main to %s", got)
	}
}

func runGit(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=selene", "GIT_AUTHOR_EMAIL=selene@localhost", "GIT_COMMITTER_NAME=selene", "GIT_COMMITTER_EMAIL=selene@localhost")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func runGitOut(t *testing.T, dir, name string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_SYSTEM=/dev/null")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, stderr.String())
	}
	return out
}

func stringsTrim(t *testing.T, b []byte) string {
	t.Helper()
	return string(bytes.TrimSpace(b))
}
