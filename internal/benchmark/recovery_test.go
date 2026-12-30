package benchmark

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRepairStagesWithoutAppendingTwice(t *testing.T) {
	root := t.TempDir()
	art := filepath.Join(root, "bench")
	run := filepath.Join(root, "runtime")
	if err := os.MkdirAll(art, 0o750); err != nil || os.MkdirAll(run, 0o750) != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(art, "workers.jsonl"), []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	body := []byte("{\"arm\":\"selene\",\"cache_state\":\"cold\",\"concurrency\":1,\"repetition\":1,\"worker_index\":0,\"status\":\"succeeded\"}\n")
	if _, err := stageBatch(run, body, stageMeta{Arm: "selene", Cache: "cold", Concurrency: 1, Repetition: 1, Offset: 4}); err != nil {
		t.Fatal(err)
	}
	action, _, err := repairBatch(art, run)
	if err != nil || action != "pending" {
		t.Fatalf("staged only: %s %v", action, err)
	}
	if err := appendVerified(art, run, body, mustHash(body)); err != nil {
		t.Fatal(err)
	}
	action, _, err = repairBatch(art, run)
	if err != nil || action != "insert" {
		t.Fatalf("after append: %s %v", action, err)
	}
	action, _, err = repairBatch(art, run)
	if err != nil || action != "insert" {
		t.Fatalf("second look still insert: %s %v", action, err)
	}
	if err := os.WriteFile(filepath.Join(art, "workers.jsonl"), []byte("old\nPARTIAL"), 0o640); err != nil {
		t.Fatal(err)
	}
	action, _, err = repairBatch(art, run)
	if err != nil || action != "truncate" {
		t.Fatalf("mismatch: %s %v", action, err)
	}
	got, err := os.ReadFile(filepath.Join(art, "workers.jsonl"))
	if err != nil || string(got) != "old\n" {
		t.Fatalf("truncated %q %v", got, err)
	}
}

func mustHash(body []byte) string {
	sum := sha256Sum(body)
	return sum
}
