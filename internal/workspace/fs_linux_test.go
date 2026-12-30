//go:build linux

package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRemoveDoesNotFollowSymlink(t *testing.T) {
	root := t.TempDir()
	parent, err := openTrustedDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFD(parent)
	outside := filepath.Join(t.TempDir(), "keep.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := removeChild(parent, "link"); err == nil {
		t.Fatal("symlink removal as a directory succeeded")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal(err)
	}
	if err := unix.Unlinkat(parent, "link", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal(err)
	}
}

func TestNestedSymlinkIsUnlinkedWithoutFollowing(t *testing.T) {
	root := t.TempDir()
	parent, err := openTrustedDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFD(parent)
	dir, err := mkdirExclusive(parent, "ws")
	if err != nil {
		t.Fatal(err)
	}
	defer closeFD(dir)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "ws", "out")); err != nil {
		t.Fatal(err)
	}
	if err := removeChild(parent, "ws"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Fatal(err)
	}
	absent, err := workspaceAbsent(root, "ws")
	if err != nil || !absent {
		t.Fatalf("absent=%v err=%v", absent, err)
	}
}

func TestRejectsParentComponents(t *testing.T) {
	root := t.TempDir()
	parent, err := openTrustedDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFD(parent)
	if _, err := mkdirExclusive(parent, ".."); err == nil {
		t.Fatal("accepted ..")
	}
	if _, err := openOrCreateChild(parent, "a/b"); err == nil {
		t.Fatal("accepted slash")
	}
}

func TestExistingSymlinkIsNotFollowed(t *testing.T) {
	root := t.TempDir()
	parent, err := openTrustedDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFD(parent)
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, "workspaces")); err != nil {
		t.Fatal(err)
	}
	if _, err := openOrCreateChild(parent, "workspaces"); err == nil {
		t.Fatal("followed a symlink")
	}
	if _, err := mkdirExclusive(parent, "workspaces"); err == nil {
		t.Fatal("replaced a symlink")
	}
}

func TestDirectoryReplacedBeforeOpenIsNotTraversed(t *testing.T) {
	root := t.TempDir()
	parent, err := openTrustedDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFD(parent)
	ws, err := mkdirExclusive(parent, "ws")
	if err != nil {
		t.Fatal(err)
	}
	closeFD(ws)
	nested := filepath.Join(root, "ws", "nested")
	if err := os.Mkdir(nested, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "secret.txt"), []byte("secret"), 0o640); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o640); err != nil {
		t.Fatal(err)
	}
	var original unix.Stat_t
	wsFD, err := unix.Openat(parent, "ws", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Fstatat(wsFD, "nested", &original, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		unix.Close(wsFD)
		t.Fatal(err)
	}
	unix.Close(wsFD)
	if original.Mode&unix.S_IFMT != unix.S_IFDIR {
		t.Fatalf("original mode %#o", original.Mode)
	}
	swapped := false
	dirHookMu.Lock()
	beforeDirOpen = func(dirfd int, name string) {
		if name != "nested" || swapped {
			return
		}
		swapped = true
		if err := unix.Renameat(dirfd, name, dirfd, "nested.orig"); err != nil {
			t.Errorf("rename: %v", err)
			return
		}
		if err := unix.Symlinkat(outside, dirfd, name); err != nil {
			t.Errorf("symlink: %v", err)
		}
	}
	dirHookMu.Unlock()
	t.Cleanup(func() {
		dirHookMu.Lock()
		beforeDirOpen = nil
		beforeDirUnlink = nil
		dirHookMu.Unlock()
	})
	if err := removeChild(parent, "ws"); err == nil {
		t.Fatal("replacement was removed")
	}
	if !swapped {
		t.Fatal("directory was not replaced before open")
	}
	got, err := os.ReadFile(keep)
	if err != nil || string(got) != "keep" {
		t.Fatalf("symlink target changed: %v %q", err, got)
	}
	secret, err := os.ReadFile(filepath.Join(root, "ws", "nested.orig", "secret.txt"))
	if err != nil || string(secret) != "secret" {
		t.Fatalf("original directory was traversed after replacement: %v %q", err, secret)
	}
	var link unix.Stat_t
	nestedFD, err := unix.Openat(parent, "ws", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(nestedFD)
	if err := unix.Fstatat(nestedFD, "nested", &link, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		t.Fatal(err)
	}
	if link.Mode&unix.S_IFMT != unix.S_IFLNK {
		t.Fatalf("replacement mode %#o", link.Mode)
	}
	if link.Dev == original.Dev && link.Ino == original.Ino {
		t.Fatal("replacement kept the original directory inode")
	}
}

func TestDirectoryReplacedBeforeUnlinkIsKept(t *testing.T) {
	root := t.TempDir()
	parent, err := openTrustedDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFD(parent)
	if _, err := mkdirExclusive(parent, "ws"); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "ws", "nested")
	if err := os.Mkdir(nested, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "gone.txt"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	dirHookMu.Lock()
	beforeDirUnlink = func(dirfd int, name string) {
		if name != "nested" {
			return
		}
		if err := unix.Renameat(dirfd, name, dirfd, "nested.old"); err != nil {
			t.Errorf("rename: %v", err)
			return
		}
		if err := unix.Mkdirat(dirfd, name, 0o750); err != nil {
			t.Errorf("mkdir: %v", err)
			return
		}
		fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Errorf("open replacement: %v", err)
			return
		}
		if err := writeNewFile(fd, "keep.txt", []byte("keep")); err != nil {
			t.Errorf("write: %v", err)
		}
		unix.Close(fd)
	}
	dirHookMu.Unlock()
	t.Cleanup(func() {
		dirHookMu.Lock()
		beforeDirOpen = nil
		beforeDirUnlink = nil
		dirHookMu.Unlock()
	})
	if err := removeChild(parent, "ws"); err == nil {
		t.Fatal("replaced directory was unlinked")
	}
	got, err := os.ReadFile(filepath.Join(root, "ws", "nested", "keep.txt"))
	if err != nil || string(got) != "keep" {
		t.Fatalf("replacement directory was removed: %v %q", err, got)
	}
}
