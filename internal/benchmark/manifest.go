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
)

type manifestFile struct {
	Path   string `json:"path"`
	Mode   string `json:"mode"`
	SHA256 string `json:"sha256"`
}

type manifest struct {
	Files []manifestFile `json:"files"`
}

func buildManifest(ctx context.Context, gitDir, sha string) (manifest, error) {
	cmd := exec.CommandContext(ctx, "git", "--git-dir", gitDir, "ls-tree", "-r", sha)
	cmd.Env = gitIsolated()
	out, err := cmd.Output()
	if err != nil {
		return manifest{}, err
	}
	var files []manifestFile
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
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
		if kind != "blob" {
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

func verifyWorkspace(root string, want manifest) error {
	seen := map[string]struct{}{}
	for _, file := range want.Files {
		if strings.Contains(file.Path, "..") || strings.HasPrefix(file.Path, "/") {
			return errGit
		}
		full := root + "/" + file.Path
		info, err := os.Lstat(full)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if file.Mode != "120000" {
				return errGit
			}
			target, err := os.Readlink(full)
			if err != nil {
				return err
			}
			sum := sha256.Sum256([]byte(target))
			if hex.EncodeToString(sum[:]) != file.SHA256 {
				return errGit
			}
		} else {
			body, err := os.ReadFile(full)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(body)
			if hex.EncodeToString(sum[:]) != file.SHA256 {
				return errGit
			}
		}
		seen[file.Path] = struct{}{}
	}
	return walkMatch(root, root, seen)
}

func walkMatch(root, dir string, seen map[string]struct{}) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == ".git" {
			continue
		}
		full := dir + "/" + name
		rel := strings.TrimPrefix(full, root+"/")
		info, err := os.Lstat(full)
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := walkMatch(root, full, seen); err != nil {
				return err
			}
			continue
		}
		if _, ok := seen[rel]; !ok {
			return errGit
		}
	}
	if dir == root && len(seen) > 0 {
		for path := range seen {
			if _, err := os.Lstat(root + "/" + path); err != nil {
				return err
			}
		}
	}
	return nil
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
