package benchmark

import (
	"context"
	"os"
	"path/filepath"
)

func (s *Service) Recover(ctx context.Context) error {
	if s == nil || s.Pool == nil {
		return nil
	}
	if s.DataDir != "" {
		reapRecorded(s.DataDir)
		s.repairAll(ctx)
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id FROM selene.benchmark_runs WHERE status IN ('accepted','running')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	for _, id := range ids {
		s.cleanupBenchmarkMirrors(id)
		_ = s.finish(ctx, id, "failed", Interrupted)
	}
	return nil
}

func (s *Service) repairAll(ctx context.Context) {
	root := filepath.Join(s.DataDir, "benchmark-runtime")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		_ = s.repairRun(ctx, entry.Name())
	}
}

func (s *Service) repairRun(ctx context.Context, runID string) error {
	action, meta, err := repairBatch(artifactDir(s.DataDir, runID), runtimeDir(s.DataDir, runID))
	if err != nil || action == "none" || action == "pending" {
		return err
	}
	item := cell{Arm: meta.Arm, Cache: meta.Cache, Concurrency: int32(meta.Concurrency), Repetition: int32(meta.Repetition)}
	var exists bool
	_ = s.Pool.QueryRow(ctx, `
		SELECT true FROM selene.benchmark_trials
		WHERE run_id=$1 AND arm=$2 AND cache_state=$3 AND concurrency=$4 AND repetition=$5`,
		runID, item.Arm, item.Cache, item.Concurrency, item.Repetition).Scan(&exists)
	if exists {
		_ = os.Remove(filepath.Join(runtimeDir(s.DataDir, runID), "staged-batch"))
		_ = os.Remove(filepath.Join(runtimeDir(s.DataDir, runID), "staged-meta.json"))
		return nil
	}
	if action == "insert" {
		body, err := os.ReadFile(filepath.Join(runtimeDir(s.DataDir, runID), "staged-batch"))
		if err != nil {
			return err
		}
		success, failed := countLines(body)
		latency := int64(0)
		if err := s.insertTrial(ctx, runID, item, "succeeded", "", &success, &failed, &latency); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(runtimeDir(s.DataDir, runID), "committed-length"), []byte(intToString(int(meta.Offset)+len(body))), 0o640)
	}
	return s.insertTrial(ctx, runID, item, "failed", Interrupted, nil, nil, nil)
}

func countLines(body []byte) (int, int) {
	success, failed := 0, 0
	for _, line := range bytesSplit(body) {
		if len(line) == 0 {
			continue
		}
		if bytesContains(line, `"status":"succeeded"`) {
			success++
		} else {
			failed++
		}
	}
	return success, failed
}

func bytesSplit(body []byte) [][]byte {
	var out [][]byte
	start := 0
	for i, b := range body {
		if b == '\n' {
			out = append(out, body[start:i])
			start = i + 1
		}
	}
	if start < len(body) {
		out = append(out, body[start:])
	}
	return out
}

func bytesContains(b []byte, s string) bool {
	return len(b) >= len(s) && stringIndex(string(b), s) >= 0
}

func stringIndex(s, part string) int {
	for i := 0; i+len(part) <= len(s); i++ {
		if s[i:i+len(part)] == part {
			return i
		}
	}
	return -1
}

func orphanEmpty(data string) {
	root := filepath.Join(data, "benchmarks")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if _, err := os.Stat(filepath.Join(data, "benchmark-runtime", entry.Name(), "token")); err != nil {
			_ = os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
}
