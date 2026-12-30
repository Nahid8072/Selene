package benchmark

import (
	"os"
	"path/filepath"
	"testing"
)

func TestColdAndWarmDirectoriesAreRemoved(t *testing.T) {
	data := t.TempDir()
	run := "11111111-1111-4111-8111-111111111111"
	shared := filepath.Join(data, "repos", "shared.git")
	if err := os.MkdirAll(filepath.Join(shared, "objects"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "HEAD"), []byte("ref: refs/heads/main\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	art := artifactDir(data, run)
	if err := os.MkdirAll(art, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config.json", "workers.jsonl", "metrics.json", "summary.json", "README.md"} {
		if err := os.WriteFile(filepath.Join(art, name), []byte("keep\n"), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(data, "benchmark-mirrors", run)
	cold := filepath.Join(root, "trial.git")
	warm := filepath.Join(root, "trial-ws-0")
	if err := os.MkdirAll(filepath.Join(cold, "objects"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(warm, ".git", "objects", "info"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(warm, ".git", "objects", "info", "alternates"), []byte(filepath.Join(shared, "objects")+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	svc := &Service{DataDir: data}
	svc.removeTemp(run, "trial")
	if _, err := os.Stat(cold); !os.IsNotExist(err) {
		t.Fatal("cold mirror remains after success cleanup")
	}
	if _, err := os.Stat(warm); !os.IsNotExist(err) {
		t.Fatal("warm workspace remains after success cleanup")
	}
	assertKept(t, shared, art)

	if err := os.MkdirAll(filepath.Join(root, "again.git", "objects"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "again-ws-0"), 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked.git")
	if err := os.Symlink(shared, link); err != nil {
		t.Fatal(err)
	}
	svc.cleanupBenchmarkMirrors(run)
	if _, err := os.Stat(filepath.Join(root, "again.git")); !os.IsNotExist(err) {
		t.Fatal("cold mirror remains after recovery cleanup")
	}
	if _, err := os.Stat(filepath.Join(root, "again-ws-0")); !os.IsNotExist(err) {
		t.Fatal("warm workspace remains after recovery cleanup")
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("symlink remains")
	}
	assertKept(t, shared, art)
}

func assertKept(t *testing.T, shared, art string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(shared, "HEAD")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config.json", "workers.jsonl", "metrics.json", "summary.json", "README.md"} {
		if _, err := os.Stat(filepath.Join(art, name)); err != nil {
			t.Fatalf("artifact %s: %v", name, err)
		}
	}
}
