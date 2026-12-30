package register

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
)

// checkBranch accepts a nonempty Git short ref. The stored value is the
// original string. git is invoked with an argument array and does not contact a remote.
func checkBranch(ctx context.Context, name string) *Error {
	if ctx.Err() != nil {
		return failCode(NotPersisted)
	}
	cmd := exec.CommandContext(ctx, "git", "check-ref-format", "--branch", name)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	cmd.Env = append(gitEnv(), "GIT_DIR="+os.DevNull)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil || errors.Is(err, exec.ErrNotFound) {
			return failCode(NotPersisted)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return failCode(InvalidDefaultBranch)
		}
		return failCode(NotPersisted)
	}
	return nil
}

func gitEnv() []string {
	env := []string{"GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}
	if path := os.Getenv("PATH"); path != "" {
		env = append(env, "PATH="+path)
	}
	if root := os.Getenv("SYSTEMROOT"); root != "" {
		env = append(env, "SYSTEMROOT="+root)
	}
	return env
}
