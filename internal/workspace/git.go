package workspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func gitEnv(home string) []string {
	env := []string{
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_SYSTEM=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"HOME=" + home,
	}
	if path := os.Getenv("PATH"); path != "" {
		env = append(env, "PATH="+path)
	}
	if root := os.Getenv("SYSTEMROOT"); root != "" {
		env = append(env, "SYSTEMROOT="+root)
	}
	return env
}

func gitAt(ctx context.Context, workspace, hooks, home string, args ...string) *exec.Cmd {
	full := []string{"-C", workspace, "-c", "core.hooksPath=" + hooks}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = gitEnv(home)
	return cmd
}

func gitRun(ctx context.Context, workspace, hooks, home string, args ...string) error {
	cmd := gitAt(ctx, workspace, hooks, home, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("git: %s", strings.TrimSpace(stderr.String()))
	}
	return nil
}

func gitOutput(ctx context.Context, workspace, hooks, home string, args ...string) (string, error) {
	cmd := gitAt(ctx, workspace, hooks, home, args...)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errGit
	}
	return strings.TrimSpace(string(out)), nil
}

func gitDirOutput(ctx context.Context, gitDir string, args ...string) (string, error) {
	full := append([]string{"--git-dir", gitDir, "-c", "core.hooksPath=" + os.DevNull}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	home, err := os.MkdirTemp("", "selene-git-home-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(home)
	cmd.Env = gitEnv(home)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errGit
	}
	return strings.TrimSpace(string(out)), nil
}

func provisionGit(ctx context.Context, dataDir, id, workspace, mirrorObjects, format, sha string) error {
	home, err := os.MkdirTemp("", "selene-git-home-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	template, err := os.MkdirTemp("", "selene-template-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(template)
	hooks := filepath.Join(workspace, ".git", "selene-hooks")
	if err := gitRun(ctx, workspace, template, home, "init", "--object-format="+format, "--template="+template); err != nil {
		return err
	}
	if err := os.MkdirAll(hooks, 0o750); err != nil {
		return err
	}
	if err := writeAlternatesFromWorkspace(workspace, mirrorObjects); err != nil {
		return err
	}
	kind, err := gitOutput(ctx, workspace, hooks, home, "cat-file", "-t", sha)
	if err != nil {
		return err
	}
	if kind != "commit" {
		return errNotCommit
	}
	if err := gitRun(ctx, workspace, hooks, home, "checkout", "--detach", sha); err != nil {
		return err
	}
	head, err := gitOutput(ctx, workspace, hooks, home, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head != sha {
		return errHead
	}
	return nil
}

// CheckoutDetached checks out sha from mirrorObjects using the same alternates
// and HEAD verification as ordinary workspace provisioning.
func CheckoutDetached(ctx context.Context, workspace, mirrorObjects, format, sha string) error {
	return provisionGit(ctx, "", "", workspace, mirrorObjects, format, sha)
}
