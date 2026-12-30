package app

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestRunRejectsNonLoopback(t *testing.T) {
	err := Run(context.Background(), func(key string) string {
		if key == "SELENE_HTTP_ADDR" {
			return "0.0.0.0:8081"
		}
		return ""
	})
	if err == nil || err.Error() != `listen address "0.0.0.0:8081": host must be 127.0.0.1` {
		t.Fatalf("err = %v", err)
	}
}

func TestHealthzWhenDatabaseUnavailable(t *testing.T) {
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
				return "postgres://selene@127.0.0.1:1/selene?sslmode=disable&connect_timeout=1"
			default:
				return ""
			}
		})
	}()

	base := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	health := waitStatus(t, base+"/healthz", http.StatusOK)
	if health["status"] != "up" {
		t.Fatalf("health = %#v", health)
	}
	ready := waitStatus(t, base+"/readyz", http.StatusServiceUnavailable)
	if ready["status"] != "not_ready" {
		t.Fatalf("ready = %#v", ready)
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

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func waitStatus(t *testing.T, url string, want int) map[string]any {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err != nil {
			last = err
			time.Sleep(50 * time.Millisecond)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s status = %d body = %s", url, resp.StatusCode, body)
		}
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatal(err)
		}
		if resp.Header.Get("X-Correlation-ID") == "" {
			t.Fatal("missing correlation header")
		}
		return decoded
	}
	t.Fatalf("request failed: %v", last)
	return nil
}
