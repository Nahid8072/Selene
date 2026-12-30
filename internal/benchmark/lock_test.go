package benchmark

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"selene/internal/config"
	"selene/internal/db"
	"selene/internal/dblock"
	"selene/internal/workspace"
)

func TestManifestMismatchFails(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	man := manifest{Files: []manifestFile{{Path: "a.txt", Mode: "100644", SHA256: "ffff"}}}
	if verifyWorkspace(root, man) == nil {
		t.Fatal("mismatch was accepted")
	}
}

func TestInternalCheckoutsDoNotNeedTheRunLock(t *testing.T) {
	raw := os.Getenv("SELENE_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	if err := config.ValidateDatabaseURL(raw); err != nil {
		t.Fatal(err)
	}
	pool, err := db.OpenPool(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx := context.Background()
	holder, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = dblock.UnlockExclusive(context.Background(), holder, dblock.CheckoutClass, "bench-repo")
		dblock.Release(holder)
	}()
	if err := dblock.LockExclusive(ctx, holder, dblock.CheckoutClass, "bench-repo"); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	gitc(t, src, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("pin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, src, "add", "a.txt")
	gitc(t, src, "-c", "user.email=s@localhost", "-c", "user.name=s", "commit", "-q", "-m", "one")
	bare := filepath.Join(t.TempDir(), "mirror.git")
	gitc(t, src, "clone", "-q", "--bare", src, bare)
	sha := bytesTrim(string(gitOut(t, bare, "rev-parse", "HEAD")))
	format := bytesTrim(string(gitOut(t, bare, "rev-parse", "--show-object-format")))
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		dir := filepath.Join(t.TempDir(), "ws")
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		go func(dir string) {
			done <- workspace.CheckoutDetached(ctx, dir, filepath.Join(bare, "objects"), format, sha)
		}(dir)
	}
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	other, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dblock.Release(other)
	ok, err := dblock.TryExclusive(ctx, other, dblock.CheckoutClass, "bench-repo")
	if err != nil || ok {
		t.Fatalf("external lock ok=%v err=%v", ok, err)
	}
}

func bytesTrim(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}
