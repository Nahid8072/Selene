//go:build linux

package benchmark

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Runtime identities are private capabilities, never D32 artifacts. Directory
// descriptors and O_NOFOLLOW prevent record reads/retirement following links.
type processDirectory struct{ fd int }

func processRunID(id string) bool {
	return id != "" && strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

func openProcessRoot(data string) (*os.File, error) {
	if !filepath.IsAbs(data) {
		return nil, errProcessReconciliation
	}
	canonical, err := filepath.EvalSymlinks(data)
	if err != nil {
		return nil, errProcessReconciliation
	}
	fd, err := unix.Open(canonical, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errProcessReconciliation
	}
	defer unix.Close(fd)
	root, err := unix.Openat(fd, "benchmark-runtime", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(root), "benchmark-runtime"), nil
}

func processDirectoryAt(root int, runID string) (*processDirectory, error) {
	if !processRunID(runID) {
		return nil, errProcessReconciliation
	}
	fd, err := unix.Openat(root, runID, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return &processDirectory{fd: fd}, nil
}

func openProcessDirectory(data, runID string) (*processDirectory, error) {
	root, err := openProcessRoot(data)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return processDirectoryAt(int(root.Fd()), runID)
}

func (d *processDirectory) close() { _ = unix.Close(d.fd) }

func (d *processDirectory) read() (procRecord, error) {
	fd, err := unix.Openat(d.fd, "process.json", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return procRecord{}, err
	}
	f := os.NewFile(uintptr(fd), "process.json")
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return procRecord{}, errProcessReconciliation
	}
	var rec procRecord
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return procRecord{}, errProcessReconciliation
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return procRecord{}, errProcessReconciliation
	}
	return rec, nil
}

func persistProcessRecord(d *processDirectory, rec procRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	// A unique temporary basename avoids colliding with a previous crash's
	// incomplete write. Only process.json is an authoritative identity.
	suffix, err := newToken()
	if err != nil {
		return err
	}
	name := ".process-" + suffix
	fd, err := unix.Openat(d.fd, name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(d.fd, name, 0)
	f := os.NewFile(uintptr(fd), name)
	if _, err := f.Write(append(raw, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := unix.Renameat(d.fd, name, d.fd, "process.json"); err != nil {
		return err
	}
	return unix.Fsync(d.fd)
}

func (d *processDirectory) retire() error {
	if err := unix.Unlinkat(d.fd, "process.json", 0); err != nil && err != unix.ENOENT {
		return err
	}
	return unix.Fsync(d.fd)
}
