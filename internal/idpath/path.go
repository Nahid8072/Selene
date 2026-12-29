// Package idpath checks identifier and artifact paths under D30–D32.
// Validation never creates a directory and never returns a filesystem path.
package idpath

import (
	"os"
	"path/filepath"
	"strings"
)

const PathRejected = "path_rejected"

// Error text is only the stable code.
type Error struct{}

func (Error) Error() string { return PathRejected }

var errPath = Error{}

var artifacts = map[string]struct{}{
	"config.json":   {},
	"workers.jsonl": {},
	"metrics.json":  {},
	"summary.json":  {},
	"README.md":     {},
}

// Check accepts id as a single child of root. root must already exist.
// A missing child is accepted and is not created.
func Check(root, id string) error {
	if !validID(id) {
		return errPath
	}
	return contain(root, id)
}

// CheckArtifact accepts one allow-listed basename directly under benchmarks/runID.
func CheckArtifact(root, runID, name string) error {
	if _, ok := artifacts[name]; !ok {
		return errPath
	}
	if strings.ContainsAny(name, `/\`) || !validID(runID) {
		return errPath
	}
	return contain(root, "benchmarks", runID, name)
}

func validID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

// contain requires the cleaned path to be the canonical root, a separator,
// and the elements, after symlink evaluation of every existing component.
func contain(root string, elems ...string) error {
	if !filepath.IsAbs(root) {
		return errPath
	}
	canon, err := filepath.EvalSymlinks(root)
	if err != nil {
		return errPath
	}
	info, err := os.Stat(canon)
	if err != nil || !info.IsDir() {
		return errPath
	}
	current := canon
	for i, elem := range elems {
		if elem == "" || elem == "." || elem == ".." || strings.ContainsAny(elem, `/\`) {
			return errPath
		}
		next := filepath.Join(current, elem)
		_, err := os.Lstat(next)
		if err != nil {
			if os.IsNotExist(err) {
				return missingRest(canon, current, elems[i:])
			}
			return errPath
		}
		resolved, err := filepath.EvalSymlinks(next)
		if err != nil {
			return errPath
		}
		if !exactChild(canon, resolved, append(append([]string{}, elems[:i]...), elem)) {
			return errPath
		}
		current = resolved
	}
	return nil
}

func missingRest(canon, current string, rest []string) error {
	joined := current
	for _, elem := range rest {
		if elem == "" || elem == "." || elem == ".." || strings.ContainsAny(elem, `/\`) {
			return errPath
		}
		joined = filepath.Join(joined, elem)
	}
	rel, err := filepath.Rel(canon, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return errPath
	}
	// Reject a sibling whose name only shares a string prefix with the root.
	want := canon
	relCurrent, err := filepath.Rel(canon, current)
	if err != nil || relCurrent == ".." || strings.HasPrefix(relCurrent, ".."+string(os.PathSeparator)) {
		return errPath
	}
	if relCurrent != "." {
		want = filepath.Join(canon, relCurrent)
	}
	for _, elem := range rest {
		want = filepath.Join(want, elem)
	}
	if filepath.Clean(joined) != filepath.Clean(want) {
		return errPath
	}
	return nil
}

func exactChild(canon, resolved string, elems []string) bool {
	want := filepath.Join(append([]string{canon}, elems...)...)
	if filepath.Clean(resolved) != filepath.Clean(want) {
		return false
	}
	rel, err := filepath.Rel(canon, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return true
}
