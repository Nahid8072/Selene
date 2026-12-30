package workspace

import "errors"

var (
	errBadName   = errors.New("bad name")
	errGit       = errors.New("git")
	errNotCommit = errors.New("not a commit")
	errHead      = errors.New("head mismatch")
)
