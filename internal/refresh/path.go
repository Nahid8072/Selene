package refresh

import (
	"os"
	"path/filepath"
	"strings"
)

func mirrorPath(dataDir, id string) (string, *Error) {
	if dataDir == "" || !filepath.IsAbs(dataDir) {
		return "", fail(StoragePathUnavailable)
	}
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return "", fail(NotFound)
	}
	root, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return "", fail(StoragePathUnavailable)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", fail(StoragePathUnavailable)
	}
	leaf := id + ".git"
	repos := filepath.Join(root, "repos")
	if _, err := os.Lstat(repos); err != nil {
		if os.IsNotExist(err) {
			path := filepath.Join(root, "repos", leaf)
			if !contained(root, path, "repos", leaf) {
				return "", fail(PathRejected)
			}
			return path, nil
		}
		return "", fail(StoragePathUnavailable)
	}
	resolved, err := filepath.EvalSymlinks(repos)
	if err != nil {
		return "", fail(PathRejected)
	}
	dir, err := os.Stat(resolved)
	if err != nil || !dir.IsDir() || !contained(root, resolved, "repos") {
		return "", fail(PathRejected)
	}
	path := filepath.Join(resolved, leaf)
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			if !contained(root, path, "repos", leaf) {
				return "", fail(PathRejected)
			}
			return path, nil
		}
		return "", fail(PathRejected)
	}
	resolvedLeaf, err := filepath.EvalSymlinks(path)
	if err != nil || !contained(root, resolvedLeaf, "repos", leaf) {
		return "", fail(PathRejected)
	}
	return resolvedLeaf, nil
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
