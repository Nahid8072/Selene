package refresh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"selene/internal/gittransport"
)

func gitCmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_SYSTEM=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	}
	if root := os.Getenv("SYSTEMROOT"); root != "" {
		env = append(env, "SYSTEMROOT="+root)
	}
	cmd.Env = env
	return cmd
}

func gitOutput(ctx context.Context, args ...string) (string, error) {
	cmd := gitCmd(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return "", errTimeout
		}
		return "", errGit
	}
	return strings.TrimSpace(stdout.String()), nil
}

func gitRun(ctx context.Context, stdin io.Reader, args ...string) error {
	cmd := gitCmd(ctx, args...)
	cmd.Stdin = stdin
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return errTimeout
		}
		detail := strings.Join(redactPaths(strings.Fields(stderr.String())), " ")
		if detail == "" {
			return errGit
		}
		return fmt.Errorf("%s: %w", detail, errGit)
	}
	return nil
}

func redactPaths(fields []string) []string {
	var out []string
	for _, field := range fields {
		if strings.HasPrefix(field, "/") || strings.Contains(field, `\`) || strings.Contains(field, ":\\") {
			continue
		}
		out = append(out, field)
	}
	return out
}

var (
	errGit     = errors.New("git")
	errTimeout = errors.New("timeout")
)

func initMirror(ctx context.Context, path, format string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	template, err := os.MkdirTemp("", "selene-template-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(template)
	var runErr error
	withUmask(func() {
		runErr = gitRun(ctx, nil, "init", "--bare", "--object-format="+format, "--template="+template, path)
		if runErr != nil {
			return
		}
		hooks := filepath.Join(path, "selene-hooks")
		if mkErr := os.MkdirAll(hooks, 0o750); mkErr != nil {
			runErr = mkErr
			return
		}
		runErr = gitRun(ctx, nil, "--git-dir", path, "config", "core.hooksPath", hooks)
	})
	return runErr
}

func objectFormat(ctx context.Context, path string) (string, error) {
	return gitOutput(ctx, "--git-dir", path, "rev-parse", "--show-object-format")
}

func haveLines(ctx context.Context, path, format string) ([]string, error) {
	cmd := gitCmd(ctx, "--git-dir", path, "rev-list", "--all")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errTimeout
		}
		return nil, nil
	}
	width := 40
	if format == "sha256" {
		width = 64
	}
	var out []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if len(line) != width {
			continue
		}
		out = append(out, line)
		if len(out) == gittransport.MaxHaves {
			break
		}
	}
	return out, nil
}

func indexPack(ctx context.Context, path, opID string, pack io.Reader) error {
	return gitRun(ctx, pack, "--git-dir", path, "index-pack", "--stdin", "--fix-thin", "--strict", "--keep=selene-sync-"+opID)
}

// IndexPackInto stores a pack in gitDir. keepID is the keep-file suffix.
func IndexPackInto(ctx context.Context, gitDir, keepID string, pack io.Reader) error {
	return indexPack(ctx, gitDir, keepID, pack)
}

// InitBare creates an empty bare repository at path.
func InitBare(ctx context.Context, path, format string) error {
	return initMirror(ctx, path, format)
}

func objectType(ctx context.Context, path, oid string) (string, error) {
	return gitOutput(ctx, "--git-dir", path, "cat-file", "-t", oid)
}

func peelTo(ctx context.Context, path, oid string) (string, error) {
	return gitOutput(ctx, "--git-dir", path, "rev-parse", "--verify", oid+"^{}")
}

func revParse(ctx context.Context, path, ref string) (string, error) {
	return gitOutput(ctx, "--git-dir", path, "rev-parse", "--verify", ref)
}

func refExists(ctx context.Context, path, ref string) (string, bool) {
	got, err := revParse(ctx, path, ref)
	if err != nil || got == "" {
		return "", false
	}
	return got, true
}

func updateRefs(ctx context.Context, path string, script []byte) error {
	return gitRun(ctx, bytes.NewReader(script), "--git-dir", path, "update-ref", "--stdin", "-z")
}

func countObjects(ctx context.Context, path string) (int64, bool) {
	if _, err := os.Stat(filepath.Join(path, "objects", "info", "alternates")); err == nil {
		return 0, false
	}
	cmd := gitCmd(ctx, "--git-dir", path, "cat-file", "--batch-check", "--batch-all-objects", "--unordered", "--buffer")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return 0, false
	}
	text := stdout.String()
	if text == "" {
		return 0, true
	}
	if !strings.HasSuffix(text, "\n") {
		return 0, false
	}
	n := int64(0)
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		n++
	}
	return n, true
}

func diskBytes(path string) (int64, bool) {
	var total int64
	err := filepath.WalkDir(path, func(name string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		return 0, false
	}
	return total, true
}
