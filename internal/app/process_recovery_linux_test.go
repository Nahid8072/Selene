//go:build linux

package app

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"selene/internal/config"
)

func TestAmbiguousBenchmarkProcessBlocksListenerWithoutDatabase(t *testing.T) {
	data := t.TempDir()
	dir := filepath.Join(data, "benchmark-runtime", "test-run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Legacy/incomplete identity is rejected before any process is inspected.
	if err := os.WriteFile(filepath.Join(dir, "process.json"), []byte(`{"pid":123,"pgid":123,"cookie":"private-test-cookie"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(freePort(t)))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := Run(ctx, func(key string) string {
		switch key {
		case config.EnvHTTPAddr:
			return address
		case config.EnvDataDir:
			return data
		}
		return ""
	})
	if err == nil || !strings.Contains(err.Error(), "benchmark process requires reconciliation") {
		t.Fatalf("unexpected startup result: %v", err)
	}
	if strings.Contains(err.Error(), "private-test-cookie") || strings.Contains(err.Error(), data) {
		t.Fatal("private record leaked")
	}
	conn, dialErr := net.DialTimeout("tcp", address, 100*time.Millisecond)
	if dialErr == nil {
		conn.Close()
		t.Fatal("listener accepted requests before recovery")
	}
}
