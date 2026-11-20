package workspace

import "errors"

var (
	errGit       = errors.New("git")
	errNotCommit = errors.New("not a commit")
	errHead      = errors.New("head mismatch")
)
