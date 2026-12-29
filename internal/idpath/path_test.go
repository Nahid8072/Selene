package idpath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckIDs(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"repo_react", "A", "a-b_c", "node-a"} {
		before := entries(t, root)
		if err := Check(root, id); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if entries(t, root) != before {
			t.Fatalf("Check created a directory for %s", id)
		}
	}

	for _, id := range []string{"", ".", "..", "../outside", "a/b", `a\b`, "foo.bar", "has space", "ü", ".hidden"} {
		if err := Check(root, id); err == nil || err.Error() != PathRejected {
			t.Fatalf("%q err = %v", id, err)
		}
	}
	if err := Check("relative", "repo_react"); err == nil || err.Error() != PathRejected {
		t.Fatalf("relative root err = %v", err)
	}
	if err := Check(filepath.Join(root, "missing"), "repo_react"); err == nil || err.Error() != PathRejected {
		t.Fatalf("missing root err = %v", err)
	}
}

func TestSymlinksAndPrefix(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "selene")
	evil := filepath.Join(parent, "selene-evil")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(evil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Check(root, "repo_react"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "repo_react")); !os.IsNotExist(err) {
		t.Fatal("accepted id was created")
	}

	if err := os.Symlink(evil, filepath.Join(root, "alias")); err != nil {
		skipSymlink(t, err)
	}
	if err := Check(root, "alias"); err == nil || err.Error() != PathRejected {
		t.Fatalf("sibling symlink err = %v", err)
	}
	if strings.Contains(errString(Check(root, "alias")), "selene-evil") {
		t.Fatal("error contains the sibling name")
	}

	outside := filepath.Join(t.TempDir(), "outside-marker")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		skipSymlink(t, err)
	}
	if err := Check(root, "link"); err == nil || err.Error() != PathRejected || strings.Contains(err.Error(), "outside-marker") {
		t.Fatalf("outside symlink err = %v", err)
	}

	inside := filepath.Join(root, "real")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inside, filepath.Join(root, "other")); err != nil {
		skipSymlink(t, err)
	}
	if err := Check(root, "other"); err == nil || err.Error() != PathRejected {
		t.Fatalf("internal symlink err = %v", err)
	}
	if err := Check(root, "real"); err != nil {
		t.Fatalf("existing directory err = %v", err)
	}

	linkedRoot := filepath.Join(parent, "linked-root")
	if err := os.Symlink(root, linkedRoot); err != nil {
		skipSymlink(t, err)
	}
	if err := Check(linkedRoot, "repo_react"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "repo_react")); !os.IsNotExist(err) {
		t.Fatal("symlink root check created a child")
	}
}

func entries(t *testing.T, dir string) string {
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

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
