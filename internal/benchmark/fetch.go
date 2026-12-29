package benchmark

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"

	"selene/internal/gittransport"
	"selene/internal/refresh"
)

func fetchInto(ctx context.Context, remote, gitDir, sha, format string) error {
	if err := refresh.InitBare(ctx, gitDir, format); err != nil {
		return err
	}
	client := &gittransport.Client{Lookup: gittransport.DefaultLookup}
	session, err := client.Discover(ctx, remote)
	if err != nil {
		return err
	}
	var pack bytes.Buffer
	if err := session.UploadPinned(ctx, sha, &pack); err != nil {
		return err
	}
	if err := refresh.IndexPackInto(ctx, gitDir, "bench", &pack); err != nil {
		return err
	}
	out, err := gitCombined(ctx, "--git-dir", gitDir, "cat-file", "-t", sha)
	if err != nil || string(bytes.TrimSpace(out)) != "commit" {
		return errGit
	}
	return nil
}

func objectFormatOf(ctx context.Context, gitDir string) (string, error) {
	out, err := gitCombined(ctx, "--git-dir", gitDir, "rev-parse", "--show-object-format")
	if err != nil {
		return "", err
	}
	return string(bytes.TrimSpace(out)), nil
}

func commitExists(ctx context.Context, gitDir, sha string) bool {
	out, err := gitCombined(ctx, "--git-dir", gitDir, "cat-file", "-t", sha)
	return err == nil && string(bytes.TrimSpace(out)) == "commit"
}

func copyReader(dst io.Writer, src io.Reader) error {
	_, err := io.Copy(dst, src)
	return err
}

func ensureDir(path string) error {
	return os.MkdirAll(path, 0o750)
}

func runtimeDir(data, run string) string {
	return filepath.Join(data, "benchmark-runtime", run)
}

func mirrorRoot(data, run, trial string) string {
	return filepath.Join(data, "benchmark-mirrors", run, trial+".git")
}

func artifactDir(data, run string) string {
	return filepath.Join(data, "benchmarks", run)
}
