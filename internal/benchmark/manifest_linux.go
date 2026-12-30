//go:build linux

package benchmark

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Walk from an opened root. Every component is opened relative to its parent
// with O_NOFOLLOW; even a substituted intermediate symlink cannot escape.
func verifyWorkspace(root string, want manifest) error {
	files := map[string]manifestFile{}
	dirs := map[string]bool{}
	for _, f := range want.Files {
		if !manifestPath(f.Path) || (f.Mode != "100644" && f.Mode != "100755" && f.Mode != "120000") {
			return errGit
		}
		if _, exists := files[f.Path]; exists {
			return errGit
		}
		files[f.Path] = f
		parts := strings.Split(f.Path, "/")
		for i := 1; i < len(parts); i++ {
			dirs[strings.Join(parts[:i], "/")] = true
		}
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return errGit
	}
	if err := verifyDirectory(os.NewFile(uintptr(fd), "workspace"), "", files, dirs); err != nil {
		return err
	}
	if len(files) != 0 || len(dirs) != 0 {
		return errGit
	}
	return nil
}

func verifyDirectory(dir *os.File, prefix string, files map[string]manifestFile, dirs map[string]bool) error {
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return errGit
	}
	for _, entry := range entries {
		name := entry.Name()
		if prefix == "" && name == ".git" {
			continue
		}
		path := prefix + name
		var st unix.Stat_t
		if unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
			return errGit
		}
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			if !dirs[path] {
				return errGit
			}
			fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if err != nil {
				return errGit
			}
			delete(dirs, path)
			if err := verifyDirectory(os.NewFile(uintptr(fd), "directory"), path+"/", files, dirs); err != nil {
				return err
			}
			continue
		}
		f, exists := files[path]
		if !exists {
			return errGit
		}
		var digest string
		if f.Mode == "120000" {
			if st.Mode&unix.S_IFMT != unix.S_IFLNK {
				return errGit
			}
			target := make([]byte, 4097)
			n, err := unix.Readlinkat(int(dir.Fd()), name, target)
			if err != nil || n == len(target) {
				return errGit
			}
			sum := sha256.Sum256(target[:n])
			digest = hex.EncodeToString(sum[:])
		} else {
			fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
			if err != nil {
				return errGit
			}
			file := os.NewFile(uintptr(fd), "file")
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() || (info.Mode().Perm()&0o111 != 0) != (f.Mode == "100755") {
				file.Close()
				return errGit
			}
			hash := sha256.New()
			_, err = io.Copy(hash, file)
			file.Close()
			if err != nil {
				return errGit
			}
			digest = hex.EncodeToString(hash.Sum(nil))
		}
		if digest != f.SHA256 {
			return errGit
		}
		delete(files, path)
	}
	return nil
}
