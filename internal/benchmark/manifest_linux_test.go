//go:build linux

package benchmark

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManifestVerifiesExactTreeWithoutFollowingLinks(t *testing.T) {
	for _, mode := range []string{"valid", "missing", "extra", "extra_dir", "content", "executable", "non_executable", "target", "symlink_as_file", "file_as_symlink", "traversal", "root_symlink", "unsupported", "duplicate", "path_escape"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			outside := t.TempDir()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.Mkdir(filepath.Join(root, "dir"), 0700))
			must(os.WriteFile(filepath.Join(root, "dir", "a"), []byte("a"), 0644))
			must(os.WriteFile(filepath.Join(root, "exec"), []byte("e"), 0755))
			must(os.Symlink("dir/a", filepath.Join(root, "link")))
			man := manifest{Files: []manifestFile{{"dir/a", "100644", sha256Sum([]byte("a"))}, {"exec", "100755", sha256Sum([]byte("e"))}, {"link", "120000", sha256Sum([]byte("dir/a"))}}}
			switch mode {
			case "missing":
				must(os.Remove(filepath.Join(root, "exec")))
			case "extra":
				must(os.WriteFile(filepath.Join(root, "extra"), nil, 0600))
			case "extra_dir":
				must(os.Mkdir(filepath.Join(root, "extra"), 0700))
			case "content":
				must(os.WriteFile(filepath.Join(root, "exec"), []byte("bad"), 0755))
			case "executable":
				must(os.Chmod(filepath.Join(root, "exec"), 0644))
			case "non_executable":
				must(os.Chmod(filepath.Join(root, "dir", "a"), 0755))
			case "target":
				must(os.Remove(filepath.Join(root, "link")))
				must(os.Symlink("exec", filepath.Join(root, "link")))
			case "symlink_as_file":
				man.Files[2].Mode = "100644"
			case "file_as_symlink":
				man.Files[0].Mode = "120000"
			case "traversal":
				must(os.WriteFile(filepath.Join(outside, "a"), []byte("a"), 0644))
				must(os.RemoveAll(filepath.Join(root, "dir")))
				must(os.Symlink(outside, filepath.Join(root, "dir")))
			case "root_symlink":
				link := filepath.Join(outside, "root")
				must(os.Symlink(root, link))
				root = link
			case "unsupported":
				man.Files[0].Mode = "160000"
			case "duplicate":
				man.Files = append(man.Files, man.Files[0])
			case "path_escape":
				man.Files[0].Path = "../a"
			}
			if err := verifyWorkspace(root, man); (err == nil) != (mode == "valid") {
				t.Fatalf("verification: %v", err)
			}
		})
	}
}

func TestManifestPinnedCommitAndUnsupportedGitEntries(t *testing.T) {
	dir := t.TempDir()
	gitc(t, dir, "init", "-q")
	name := " spaced\tname\n.txt"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("pinned"), 0644); err != nil {
		t.Fatal(err)
	}
	gitc(t, dir, "add", ".")
	gitc(t, dir, "-c", "user.name=test", "-c", "user.email=test@localhost", "commit", "-qm", "pin")
	sha := strings.TrimSpace(string(gitOut(t, dir, "rev-parse", "HEAD")))
	if err := os.WriteFile(filepath.Join(dir, name), []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	man, err := buildManifest(context.Background(), filepath.Join(dir, ".git"), sha)
	if err != nil || len(man.Files) != 1 || man.Files[0].Path != name || man.Files[0].SHA256 != sha256Sum([]byte("pinned")) {
		t.Fatalf("manifest %#v %v", man, err)
	}
	gitc(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+sha+",submodule")
	gitc(t, dir, "-c", "user.name=test", "-c", "user.email=test@localhost", "commit", "-qm", "gitlink")
	sha = strings.TrimSpace(string(gitOut(t, dir, "rev-parse", "HEAD")))
	if _, err := buildManifest(context.Background(), filepath.Join(dir, ".git"), sha); err == nil {
		t.Fatal("gitlink accepted")
	}
}
