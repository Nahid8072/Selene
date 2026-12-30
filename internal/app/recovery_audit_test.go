package app

import (
	"context"
	"crypto/rand"
	"net"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	"selene/internal/config"
	"selene/internal/db"
	"selene/internal/register"
)

func TestInterruptedSyncIsFailedBeforeListen(t *testing.T) {
	raw := os.Getenv("SELENE_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := db.OpenPool(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	reg := &register.Service{DataDir: data, Lookup: func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.0.2.10")}, nil
	}, Begin: pool.Begin}
	id := auditUUID(t)
	pin := "0123456789abcdef0123456789abcdef01234567"
	created, regErr := reg.Create(ctx, "corr-recover", []byte(`{"name":"Recover","default_branch":"main","remote_url":"https://origin.test/`+id+`/repo.git"}`))
	if regErr != nil {
		t.Fatalf("register: %s", regErr.Code)
	}
	opID := auditUUID(t)
	if _, err := pool.Exec(ctx, `UPDATE selene.repositories SET status = 'syncing', cached_commit = $2 WHERE id = $1`, created.ID, pin); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE selene.cache_entries SET state = 'warming' WHERE repository_id = $1`, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO selene.operations (id, type, status, repository_id, correlation_id, started_at)
		VALUES ($1, 'repository_sync', 'running', $2, 'corr-recover', now())`, opID, created.ID); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(runCtx, func(key string) string {
			switch key {
			case config.EnvHTTPAddr:
				return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
			case config.EnvDatabaseURL:
				return raw
			case config.EnvDataDir:
				return data
			default:
				return ""
			}
		})
	}()
	base := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	waitStatus(t, base+"/healthz", http.StatusOK)
	var status, code, repoStatus, cached string
	if err := pool.QueryRow(ctx, `SELECT status, COALESCE(error_code, '') FROM selene.operations WHERE id = $1`, opID).Scan(&status, &code); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || code != "interrupted" {
		t.Fatalf("operation = %s %s", status, code)
	}
	if err := pool.QueryRow(ctx, `SELECT status, cached_commit FROM selene.repositories WHERE id = $1`, created.ID).Scan(&repoStatus, &cached); err != nil {
		t.Fatal(err)
	}
	if repoStatus != "degraded" || cached != pin {
		t.Fatalf("repository = %s pin=%s", repoStatus, cached)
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

func auditUUID(t *testing.T) string {
	t.Helper()
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal(err)
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 36)
	pos := 0
	for i, b := range buf {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out[pos] = '-'
			pos++
		}
		out[pos] = hexdigits[b>>4]
		out[pos+1] = hexdigits[b&0x0f]
		pos += 2
	}
	return string(out)
}
