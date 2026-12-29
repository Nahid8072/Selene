package remoteurl

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// fileInside reports whether a file URL's canonical target stays inside fixture.
// A false result is not an error by itself; the caller maps it to unsupported_scheme.
func fileInside(u *url.URL, fixture string) (string, bool) {
	if fixture == "" || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	host := u.Hostname()
	if host != "" && !strings.EqualFold(host, "localhost") {
		return "", false
	}
	osPath := filepath.Clean(urlPath(u.Path))
	if osPath == "" || !filepath.IsAbs(osPath) {
		return "", false
	}
	fixtureCanon, err := filepath.EvalSymlinks(fixture)
	if err != nil {
		return "", false
	}
	target, ok := resolveExisting(osPath)
	if !ok {
		return "", false
	}
	rel, err := filepath.Rel(fixtureCanon, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", false
	}
	return fileSlash(target), true
}

func urlPath(urlPath string) string {
	if len(urlPath) >= 3 && urlPath[0] == '/' && urlPath[2] == ':' {
		urlPath = urlPath[1:]
	}
	return filepath.FromSlash(urlPath)
}

func fileSlash(path string) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return slash
}

// resolveExisting returns the symlink-evaluated path when it exists, or the
// lexical path under the evaluated existing ancestor when it does not.
func resolveExisting(osPath string) (string, bool) {
	if resolved, err := filepath.EvalSymlinks(osPath); err == nil {
		return resolved, true
	}
	cur := osPath
	var missing []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		missing = append([]string{filepath.Base(cur)}, missing...)
		if _, err := os.Lstat(parent); err != nil {
			if os.IsNotExist(err) {
				cur = parent
				continue
			}
			return "", false
		}
		base, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return "", false
		}
		st, err := os.Stat(base)
		if err != nil || !st.IsDir() {
			return "", false
		}
		joined := base
		for _, part := range missing {
			if part == "." || part == ".." || strings.ContainsAny(part, `/\`) {
				return "", false
			}
			joined = filepath.Join(joined, part)
		}
		return filepath.Clean(joined), true
	}
}
