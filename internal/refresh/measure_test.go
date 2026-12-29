package refresh

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCountObjectsMatchesDistinctObjects(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "git", "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "git", "add", "a.txt")
	runGit(t, root, "git", "-c", "user.email=selene@localhost", "-c", "user.name=selene", "commit", "-q", "-m", "one")
	gitDir := filepath.Join(root, ".git")
	count, ok := countObjects(context.Background(), gitDir)
	if !ok || count < 3 {
		t.Fatalf("count = %d ok=%v", count, ok)
	}
	disk, diskOK := diskBytes(gitDir)
	if !diskOK || disk <= count {
		t.Fatalf("disk = %d ok=%v count=%d", disk, diskOK, count)
	}
	alt := filepath.Join(gitDir, "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(alt), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alt, []byte("\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, ok := countObjects(context.Background(), gitDir); ok {
		t.Fatal("alternates produced an object count")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	os.Remove(alt)
	if _, ok := countObjects(cancelled, gitDir); ok {
		t.Fatal("cancelled enumeration produced an object count")
	}
}
