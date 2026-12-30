//go:build !linux

package benchmark

import (
	"context"
	"os/exec"
)

func execCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}

func releaseChild(string, string, *exec.Cmd) error { return errGit }

func reapRecorded(context.Context, string) error { return errProcessReconciliation }
