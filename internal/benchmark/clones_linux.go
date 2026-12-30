//go:build linux

package benchmark

import (
	"os"

	"golang.org/x/sys/unix"
)

func removeCloneDirectory(parent int) error {
	return removeCloneEntry(parent, "clones")
}

// All names come from an open directory, never from a path in worker output.
// Openat/Unlinkat ensure symlink substitution cannot redirect recursive cleanup.
func removeCloneEntry(parent int, name string) error {
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err == unix.ENOENT {
		return nil
	}
	if err == unix.ENOTDIR || err == unix.ELOOP {
		return unix.Unlinkat(parent, name, 0)
	}
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), "clones")
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := removeCloneEntry(fd, entry.Name()); err != nil {
			return err
		}
	}
	return unix.Unlinkat(parent, name, unix.AT_REMOVEDIR)
}
