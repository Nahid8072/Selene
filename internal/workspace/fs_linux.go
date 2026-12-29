//go:build linux

package workspace

import (
	"errors"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

const dirMode = 0o750

func openTrustedDir(path string) (int, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		unix.Close(fd)
		return -1, errNotDir
	}
	return fd, nil
}

func openOrCreateChild(parent int, name string) (int, error) {
	if !oneComponent(name) {
		return -1, errBadName
	}
	err := unix.Mkdirat(parent, name, dirMode)
	if err != nil && !errors.Is(err, unix.EEXIST) {
		return -1, err
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	if err := sameDirectory(parent, name, fd); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func mkdirExclusive(parent int, name string) (int, error) {
	if !oneComponent(name) {
		return -1, errBadName
	}
	if err := unix.Mkdirat(parent, name, dirMode); err != nil {
		return -1, err
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	if err := sameDirectory(parent, name, fd); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func openExistingDir(parent int, name string) (int, error) {
	if !oneComponent(name) {
		return -1, errBadName
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	if err := sameDirectory(parent, name, fd); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func writeNewFile(dirfd int, name string, data []byte) error {
	if !oneComponent(name) {
		return errBadName
	}
	fd, err := unix.Openat(dirfd, name, unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_WRONLY|unix.O_CLOEXEC, 0o640)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), name)
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func removeChild(parent int, name string) error {
	if !oneComponent(name) {
		return errBadName
	}
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errBadType
	}
	callDirOpen(parent, name)
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := sameInode(fd, st); err != nil {
		return err
	}
	if err := removeTree(fd); err != nil {
		return err
	}
	callDirUnlink(parent, name)
	var again unix.Stat_t
	if err := unix.Fstatat(parent, name, &again, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if again.Dev != st.Dev || again.Ino != st.Ino || again.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errRace
	}
	return unix.Unlinkat(parent, name, unix.AT_REMOVEDIR)
}

func removeTree(dirfd int) error {
	dup, err := unix.Dup(dirfd)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(dup), "dir")
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		if name == "." || name == ".." || !oneComponent(name) {
			continue
		}
		var st unix.Stat_t
		if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			callDirOpen(dirfd, name)
			child, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if err != nil {
				return err
			}
			if err := sameInode(child, st); err != nil {
				unix.Close(child)
				return err
			}
			err = removeTree(child)
			unix.Close(child)
			if err != nil {
				return err
			}
			callDirUnlink(dirfd, name)
			var again unix.Stat_t
			if err := unix.Fstatat(dirfd, name, &again, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				return err
			}
			if again.Dev != st.Dev || again.Ino != st.Ino || again.Mode&unix.S_IFMT != unix.S_IFDIR {
				return errRace
			}
			if err := unix.Unlinkat(dirfd, name, unix.AT_REMOVEDIR); err != nil {
				return err
			}
		case unix.S_IFREG, unix.S_IFLNK:
			if err := unix.Unlinkat(dirfd, name, 0); err != nil {
				return err
			}
		default:
			return errBadType
		}
	}
	return nil
}

func sameDirectory(parent int, name string, fd int) error {
	var nost unix.Stat_t
	if err := unix.Fstatat(parent, name, &nost, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if nost.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errBadType
	}
	return sameInode(fd, nost)
}

func sameInode(fd int, want unix.Stat_t) error {
	var got unix.Stat_t
	if err := unix.Fstat(fd, &got); err != nil {
		return err
	}
	if got.Mode&unix.S_IFMT != unix.S_IFDIR || got.Dev != want.Dev || got.Ino != want.Ino {
		return errRace
	}
	return nil
}

func oneComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !containsSlash(name)
}

func containsSlash(name string) bool {
	for i := 0; i < len(name); i++ {
		if name[i] == '/' {
			return true
		}
	}
	return false
}

var (
	errNotDir  = errors.New("not a directory")
	errBadType = errors.New("unexpected file type")
	errRace    = errors.New("directory changed")

	dirHookMu       sync.Mutex
	beforeDirOpen   func(parent int, name string)
	beforeDirUnlink func(parent int, name string)
)

func callDirOpen(parent int, name string) {
	dirHookMu.Lock()
	fn := beforeDirOpen
	dirHookMu.Unlock()
	if fn != nil {
		fn(parent, name)
	}
}

func callDirUnlink(parent int, name string) {
	dirHookMu.Lock()
	fn := beforeDirUnlink
	dirHookMu.Unlock()
	if fn != nil {
		fn(parent, name)
	}
}

func writeAlternates(dataDir, id, mirrorObjects string) error {
	root, err := openTrustedDir(dataDir)
	if err != nil {
		return err
	}
	defer closeFD(root)
	parent, err := openExistingDir(root, "workspaces")
	if err != nil {
		return err
	}
	defer closeFD(parent)
	ws, err := openExistingDir(parent, id)
	if err != nil {
		return err
	}
	defer closeFD(ws)
	gitDir, err := openExistingDir(ws, ".git")
	if err != nil {
		return err
	}
	defer closeFD(gitDir)
	objects, err := openExistingDir(gitDir, "objects")
	if err != nil {
		return err
	}
	defer closeFD(objects)
	info, err := openOrCreateChild(objects, "info")
	if err != nil {
		return err
	}
	defer closeFD(info)
	return writeNewFile(info, "alternates", []byte(mirrorObjects+"\n"))
}

func writeAlternatesFromWorkspace(workspace, mirrorObjects string) error {
	root, err := openTrustedDir(workspace)
	if err != nil {
		return err
	}
	defer closeFD(root)
	gitDir, err := openExistingDir(root, ".git")
	if err != nil {
		return err
	}
	defer closeFD(gitDir)
	objects, err := openExistingDir(gitDir, "objects")
	if err != nil {
		return err
	}
	defer closeFD(objects)
	info, err := openOrCreateChild(objects, "info")
	if err != nil {
		return err
	}
	defer closeFD(info)
	return writeNewFile(info, "alternates", []byte(mirrorObjects+"\n"))
}

func closeFD(fd int) {
	if fd >= 0 {
		unix.Close(fd)
	}
}

func createWorkspaceDir(dataDir, id string) error {
	root, err := openTrustedDir(dataDir)
	if err != nil {
		return err
	}
	defer closeFD(root)
	parent, err := openOrCreateChild(root, "workspaces")
	if err != nil {
		return err
	}
	defer closeFD(parent)
	fd, err := mkdirExclusive(parent, id)
	if err != nil {
		return err
	}
	closeFD(fd)
	return nil
}

func removeWorkspaceDir(dataDir, id string) error {
	root, err := openTrustedDir(dataDir)
	if err != nil {
		return err
	}
	defer closeFD(root)
	parent, err := openExistingDir(root, "workspaces")
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	defer closeFD(parent)
	return removeChild(parent, id)
}

func workspaceAbsent(dataDir, id string) (bool, error) {
	root, err := openTrustedDir(dataDir)
	if err != nil {
		return false, err
	}
	defer closeFD(root)
	parent, err := openExistingDir(root, "workspaces")
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return true, nil
		}
		return false, err
	}
	defer closeFD(parent)
	var st unix.Stat_t
	err = unix.Fstatat(parent, id, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, nil
}
