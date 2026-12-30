package benchmark

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"selene/internal/workspace"
)

func TestGitHubColdFetch(t *testing.T) {
	if os.Getenv("SELENE_GITHUB_ACCEPTANCE") == "" {
		t.Skip("set SELENE_GITHUB_ACCEPTANCE=1 to fetch a public repository")
	}
	out, err := exec.Command("git", "ls-remote", "https://github.com/facebook/react.git", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Fields(string(out))[0]
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dir := t.TempDir()
	mirror := filepath.Join(dir, "cold.git")
	if err := fetchInto(ctx, "https://github.com/facebook/react.git", mirror, sha, "sha1"); err != nil {
		t.Fatalf("smart http fetch: %v", err)
	}
	if !commitExists(ctx, mirror, sha) {
		t.Fatal("pinned commit missing from temporary mirror")
	}
	ws := filepath.Join(dir, "ws")
	if err := os.MkdirAll(ws, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := workspace.CheckoutDetached(ctx, ws, filepath.Join(mirror, "objects"), "sha1", sha); err != nil {
		t.Fatalf("provision: %v", err)
	}
	head, err := exec.Command("git", "-C", ws, "rev-parse", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != sha {
		t.Fatalf("HEAD %q err %v", head, err)
	}
}
