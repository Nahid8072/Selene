package register

import (
	"os"
	"path/filepath"
	"strings"
)

// mirrorPath returns the absolute cache path for repos/<id>.git.
// It creates nothing. A missing or unsafe data directory is storage_path_unavailable.
// An existing component that leaves the canonical root is path_rejected.
func mirrorPath(dataDir, id string) (string, *Error) {
	if dataDir == "" || !filepath.IsAbs(dataDir) || strings.ContainsAny(id, `/\`) || id == "" || id == "." || id == ".." {
		if dataDir == "" || !filepath.IsAbs(dataDir) {
			return "", failCode(StoragePathUnavailable)
		}
		return "", failCode(PathRejected)
	}
	root, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return "", failCode(StoragePathUnavailable)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", failCode(StoragePathUnavailable)
	}
	leaf := id + ".git"
	repos := filepath.Join(root, "repos")
	if _, err := os.Lstat(repos); err != nil {
		if os.IsNotExist(err) {
			path := filepath.Join(root, "repos", leaf)
			if !contained(root, path, "repos", leaf) {
				return "", failCode(PathRejected)
			}
			return path, nil
		}
		return "", failCode(StoragePathUnavailable)
	}
	resolvedRepos, err := filepath.EvalSymlinks(repos)
	if err != nil {
		return "", failCode(PathRejected)
	}
	dir, err := os.Stat(resolvedRepos)
	if err != nil || !dir.IsDir() || !contained(root, resolvedRepos, "repos") {
		return "", failCode(PathRejected)
	}
	path := filepath.Join(resolvedRepos, leaf)
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			if !contained(root, path, "repos", leaf) {
				return "", failCode(PathRejected)
			}
			return path, nil
		}
		return "", failCode(PathRejected)
	}
	resolvedLeaf, err := filepath.EvalSymlinks(path)
	if err != nil || !contained(root, resolvedLeaf, "repos", leaf) {
		return "", failCode(PathRejected)
	}
	return filepath.Join(root, "repos", leaf), nil
}

func contained(root, target string, elems ...string) bool {
	want := filepath.Join(append([]string{root}, elems...)...)
	if filepath.Clean(target) != filepath.Clean(want) {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return true
}
