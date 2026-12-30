package app

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestReadyzWhenDatabaseAvailable(t *testing.T) {
	raw := os.Getenv("SELENE_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(ctx, func(key string) string {
			switch key {
			case "SELENE_HTTP_ADDR":
				return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
			case "SELENE_DATABASE_URL":
				return raw
			default:
				return ""
			}
		})
	}()

	base := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	select {
	case err := <-errCh:
		t.Fatalf("server exited before listen: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	health := waitStatus(t, base+"/healthz", http.StatusOK)
	if health["status"] != "up" {
		t.Fatalf("health = %#v", health)
	}
	ready := waitStatus(t, base+"/readyz", http.StatusOK)
	if ready["status"] != "ready" {
		t.Fatalf("ready = %#v", ready)
	}
	resp, err := http.Get(base + "/api/v1/security")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("security status = %d", resp.StatusCode)
	}
	var security map[string]string
	if err := json.Unmarshal(body, &security); err != nil {
		t.Fatal(err)
	}
	if security["enforcement"] != "not_enforced" {
		t.Fatalf("security = %#v", security)
	}
	repo, err := http.Get(base + "/api/v1/repositories")
	if err != nil {
		t.Fatal(err)
	}
	repo.Body.Close()
	if repo.StatusCode != http.StatusOK {
		t.Fatalf("repositories status = %d", repo.StatusCode)
	}
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}
