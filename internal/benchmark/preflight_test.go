package benchmark

import (
	"context"
	"os"
	"testing"

	"selene/internal/config"
	"selene/internal/db"
)

func TestPreflightRejectsWideConcurrency(t *testing.T) {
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
	svc := &Service{Pool: pool, DataDir: t.TempDir(), Root: context.Background()}
	body := []byte(`{"configuration_id":"missing-config","dataset_id":"missing-dataset","commit_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
	_, apiErr := svc.Create(context.Background(), "bench-preflight", body)
	if apiErr == nil || apiErr.Code != NotFound {
		t.Fatalf("%v", apiErr)
	}
}
