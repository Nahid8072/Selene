package register

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"selene/internal/config"
	"selene/internal/db"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRegistrationTransaction(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	svc := newTestService(t, pool, data)
	id := newTestID(t)
	raw := `{"name":"  React  ","default_branch":"feature/one","remote_url":"HTTPS://GitHub.COM:443/facebook/` + id + `/React.git"}`
	got, err := svc.Create(ctx, "corr-reg", []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "React" || got.RemoteURL != "https://github.com/facebook/"+id+"/React.git" || got.Provider != "github" || got.Status != "registered" || got.DefaultBranch != "feature/one" || got.CorrelationID != "corr-reg" {
		t.Fatalf("repository = %#v", got)
	}
	if got.CachedCommit != nil || got.LastSyncedAt != nil {
		t.Fatal("registration stored a commit or sync time")
	}
	assertAbsent(t, filepath.Join(data, "repos"))
	var state string
	var leases int
	var cachePath, eventID, eventType, attributes, eventCorrelation string
	if err := pool.QueryRow(ctx, `
		SELECT c.state, c.lease_count, r.cache_path, e.id, e.event_type, e.attributes::text, e.correlation_id
		FROM selene.repositories r
		JOIN selene.cache_entries c ON c.repository_id = r.id
		JOIN selene.operation_events e ON e.repository_id = r.id
		WHERE r.id = $1`, got.ID).Scan(&state, &leases, &cachePath, &eventID, &eventType, &attributes, &eventCorrelation); err != nil {
		t.Fatal(err)
	}
	if state != "empty" || leases != 0 || eventType != "repository_registered" || attributes != "{}" || eventCorrelation != "corr-reg" || eventID == got.ID {
		t.Fatalf("rows state=%s leases=%d event=%s attr=%s id=%s", state, leases, eventType, attributes, eventID)
	}
	if _, statErr := os.Stat(cachePath); !os.IsNotExist(statErr) {
		t.Fatal("cache path was created")
	}
	if !stringsHasSuffix(cachePath, filepath.Join("repos", got.ID+".git")) {
		t.Fatalf("cache path does not end at the repository leaf")
	}

	_, err = svc.Create(ctx, "corr-reg", []byte(`{"name":"Again","default_branch":"main","remote_url":"https://github.com/facebook/`+id+`/React.git"}`))
	if err == nil || err.Code != RepositoryAlreadyRegistered || err.Status != 409 {
		t.Fatalf("duplicate = %#v", err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM selene.repositories WHERE remote_url = $1`, got.RemoteURL).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("rows = %d", count)
	}

	slash, err := svc.Create(ctx, "corr-2", []byte(`{"name":"Slash","default_branch":"main","remote_url":"https://github.com/facebook/`+id+`/React.git/"}`))
	if err != nil || slash.RemoteURL != "https://github.com/facebook/"+id+"/React.git/" {
		t.Fatalf("trailing slash = %#v %v", slash, err)
	}
	lower, err := svc.Create(ctx, "corr-3", []byte(`{"name":"Lower","default_branch":"main","remote_url":"https://github.com/facebook/`+id+`/react.git"}`))
	if err != nil || lower.RemoteURL != "https://github.com/facebook/"+id+"/react.git" {
		t.Fatalf("path case = %#v %v", lower, err)
	}

	explicit, err := svc.Create(ctx, "corr-4", []byte(`{"name":"Self","provider":"self_hosted","default_branch":"main","remote_url":"https://github.com/other/`+id+`.git"}`))
	if err != nil || explicit.Provider != "self_hosted" {
		t.Fatalf("explicit provider = %#v %v", explicit, err)
	}
	other, err := svc.Create(ctx, "corr-5", []byte(`{"name":"Look","default_branch":"main","remote_url":"https://www.github.com/`+id+`.git"}`))
	if err != nil || other.Provider != "other" {
		t.Fatalf("lookalike = %#v %v", other, err)
	}
	gitlab, err := svc.Create(ctx, "corr-6", []byte(`{"name":"Lab","default_branch":"main","remote_url":"https://gitlab.com/group/`+id+`.git"}`))
	if err != nil || gitlab.Provider != "gitlab" {
		t.Fatalf("gitlab = %#v %v", gitlab, err)
	}

	svc.FailEvent = true
	rollbackURL := "https://example.com/rollback-" + id + ".git"
	if _, err := svc.Create(ctx, "corr-7", []byte(`{"name":"Rollback","default_branch":"main","remote_url":"`+rollbackURL+`"}`)); err == nil || err.Code != NotPersisted {
		t.Fatalf("rollback err = %v", err)
	}
	if countURL(t, pool, rollbackURL) != 0 {
		t.Fatal("failed event insert left a repository row")
	}
	assertAbsent(t, filepath.Join(data, "repos"))
}

func TestConcurrentDuplicate(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if err := db.MigratePool(ctx, pool); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, pool, t.TempDir())
	body := []byte(`{"name":"Race","default_branch":"main","remote_url":"https://example.com/race-` + newTestID(t) + `.git"}`)
	var wg sync.WaitGroup
	errs := make(chan *Error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Create(ctx, "race", body)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	wins, duplicates := 0, 0
	for err := range errs {
		if err == nil {
			wins++
			continue
		}
		if err.Code == RepositoryAlreadyRegistered {
			duplicates++
			continue
		}
		t.Fatalf("concurrent err = %#v", err)
	}
	if wins != 1 || duplicates != 1 {
		t.Fatalf("wins=%d duplicates=%d", wins, duplicates)
	}
}

func newTestService(t *testing.T, pool *pgxpool.Pool, data string) *Service {
	t.Helper()
	return &Service{
		DataDir: data,
		Lookup: func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("8.8.8.8")}, nil
		},
		Begin: pool.Begin,
	}
}

func newTestID(t *testing.T) string {
	t.Helper()
	id, err := newUUIDv4()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	raw := os.Getenv("SELENE_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	if err := config.ValidateDatabaseURL(raw); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := db.OpenPool(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func countURL(t *testing.T, pool *pgxpool.Pool, remote string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM selene.repositories WHERE remote_url = $1`, remote).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func assertAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("path exists or could not be checked: %v", err)
	}
}

func stringsHasSuffix(path, suffix string) bool {
	return len(path) >= len(suffix) && path[len(path)-len(suffix):] == suffix
}
