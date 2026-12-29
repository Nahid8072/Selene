package benchmark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"unicode/utf8"
)

type manifestFile struct {
	Path   string `json:"path"`
	Mode   string `json:"mode"`
	SHA256 string `json:"sha256"`
}

type manifest struct {
	Files []manifestFile `json:"files"`
}

func manifestPath(path string) bool {
	if path == "" || !utf8.ValidString(path) || strings.ContainsAny(path, "\\\x00") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." || part == ".git" {
			return false
		}
	}
	return true
}

func buildManifest(ctx context.Context, gitDir, sha string) (manifest, error) {
	if !fullSHA(sha) {
		return manifest{}, errGit
	}
	cmd := exec.CommandContext(ctx, "git", "--git-dir", gitDir, "ls-tree", "-rz", sha)
	cmd.Env = gitIsolated()
	out, err := cmd.Output()
	if err != nil {
		return manifest{}, err
	}
	var files []manifestFile
	for _, line := range strings.Split(string(out), "\x00") {
		if line == "" {
			continue
		}
		meta, path, ok := strings.Cut(line, "\t")
		if !ok {
			return manifest{}, errGit
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 {
			return manifest{}, errGit
		}
		mode, kind, oid := fields[0], fields[1], fields[2]
		if kind != "blob" || !manifestPath(path) || (mode != "100644" && mode != "100755" && mode != "120000") {
			return manifest{}, errGit
		}
		sum, err := blobSHA(ctx, gitDir, oid)
		if err != nil {
			return manifest{}, err
		}
		files = append(files, manifestFile{Path: path, Mode: mode, SHA256: sum})
	}
	return manifest{Files: files}, nil
}

func blobSHA(ctx context.Context, gitDir, oid string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "--git-dir", gitDir, "cat-file", "blob", oid)
	cmd.Env = gitIsolated()
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:]), nil
}

func writeManifest(path string, man manifest) error {
	raw, err := json.Marshal(man)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o640)
}

func gitIsolated() []string {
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
	return env
}

func gitCombined(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = gitIsolated()
	var buf bytes.Buffer
	cmd.Stderr = &buf
	out, err := cmd.Output()
	if err != nil {
		return append(out, buf.Bytes()...), err
	}
	return out, nil
}
