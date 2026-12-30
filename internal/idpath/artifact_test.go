package idpath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArtifacts(t *testing.T) {
	root := t.TempDir()
	before := entries(t, root)
	for _, name := range []string{"config.json", "workers.jsonl", "metrics.json", "summary.json", "README.md"} {
		if err := CheckArtifact(root, "run1", name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if entries(t, root) != before {
		t.Fatal("artifact check created a directory")
	}

	for _, name := range []string{"readme.md", "Config.json", "notes.txt", "config.json.bak", "dir/config.json", `config.json\x`, ""} {
		if err := CheckArtifact(root, "run1", name); err == nil || err.Error() != PathRejected {
			t.Fatalf("%q err = %v", name, err)
		}
	}
	if err := CheckArtifact(root, "run/1", "config.json"); err == nil || err.Error() != PathRejected {
		t.Fatalf("nested run id err = %v", err)
	}
	if err := CheckArtifact(root, "..", "config.json"); err == nil || err.Error() != PathRejected {
		t.Fatalf("bad run id err = %v", err)
	}
}

func TestArtifactSymlinks(t *testing.T) {
	root := t.TempDir()
	run := filepath.Join(root, "benchmarks", "run1")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.Mkdir(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(run, "config.json")); err != nil {
		skipSymlink(t, err)
	}
	if err := CheckArtifact(root, "run1", "config.json"); err == nil || err.Error() != PathRejected {
		t.Fatalf("artifact symlink err = %v", err)
	}

	evilRoot := t.TempDir()
	evil := filepath.Join(evilRoot, "benchmarks-evil")
	if err := os.Mkdir(evil, 0o755); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(evilRoot, "data")
	if err := os.Mkdir(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evil, filepath.Join(base, "benchmarks")); err != nil {
		skipSymlink(t, err)
	}
	err := CheckArtifact(base, "run1", "README.md")
	if err == nil || err.Error() != PathRejected || strings.Contains(err.Error(), "benchmarks-evil") {
		t.Fatalf("benchmarks symlink err = %v", err)
	}
}
