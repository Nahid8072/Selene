package benchmark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

func (s *Service) storeLines(ctx context.Context, runID string, item cell, lines []workerLine) error {
	body, err := encodeLines(lines)
	if err != nil {
		return err
	}
	runtime := runtimeDir(s.DataDir, runID)
	info, _ := os.Stat(filepath.Join(artifactDir(s.DataDir, runID), "workers.jsonl"))
	var offset int64
	if info != nil {
		offset = info.Size()
	}
	hash, err := stageBatch(runtime, body, stageMeta{Arm: item.Arm, Cache: item.Cache, Concurrency: int(item.Concurrency), Repetition: int(item.Repetition), Offset: offset})
	if err != nil {
		return err
	}
	if err := appendVerified(artifactDir(s.DataDir, runID), runtime, body, hash); err != nil {
		return s.insertTrial(ctx, runID, item, "failed", Interrupted, nil, nil, nil)
	}
	success, failed, latency := batchEvidence(body, item)
	status := "succeeded"
	if success == nil {
		return s.insertTrial(ctx, runID, item, "failed", Interrupted, nil, nil, nil)
	}
	if err := s.insertTrial(ctx, runID, item, status, "", success, failed, latency); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(runtime, "committed-length"), []byte(intToString(int(offset)+len(body))), 0o640)
}

func encodeLines(lines []workerLine) ([]byte, error) {
	var buf bytes.Buffer
	for _, line := range lines {
		raw, err := json.Marshal(line)
		if err != nil {
			return nil, err
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

func (s *Service) insertTrial(ctx context.Context, runID string, item cell, status, code string, success, failed *int, latency *int64) error {
	id, err := newToken()
	if err != nil {
		return err
	}
	id = uuidFrom(id)
	mirror := "not_applicable"
	if item.Arm == "selene" {
		mirror = item.Cache
	}
	hit := "not_applicable"
	if item.Arm == "selene" {
		hit = "unavailable"
	}
	var errCode *string
	if code != "" {
		errCode = &code
	}
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO selene.benchmark_trials (
			id, run_id, arm, cache_state, mirror_state, page_cache_state, concurrency, repetition,
			status, workers_artifact, worker_count, success_count, failure_count, started_at, completed_at, error_code,
			provisioning_latency_ms, provisioning_latency_ms_state, provisioning_latency_ms_source,
			average_checkout_time_ms, average_checkout_time_ms_state, average_checkout_time_ms_source,
			upstream_bytes_sent, upstream_bytes_sent_state, upstream_bytes_sent_source,
			upstream_bytes_received, upstream_bytes_received_state, upstream_bytes_received_source,
			cpu_percent, cpu_percent_state, cpu_percent_source,
			memory_bytes, memory_bytes_state, memory_bytes_source,
			block_read_bytes, block_read_bytes_state, block_read_bytes_source,
			block_write_bytes, block_write_bytes_state, block_write_bytes_source,
			origin_fetched_objects, origin_fetched_objects_state, origin_fetched_objects_source,
			locally_reused_objects, locally_reused_objects_state, locally_reused_objects_source,
			cache_hit_rate, cache_hit_rate_state, cache_hit_rate_source
		) VALUES (
			$1,$2,$3,$4,$5,'unknown',$6,$7,$8,'workers.jsonl',$9,$10,$11,now(),now(),$12,
			$13::bigint, CASE WHEN $13::bigint IS NULL THEN 'unavailable' ELSE 'measured' END,
			CASE WHEN $13::bigint IS NULL THEN NULL ELSE 'worker_clock' END,
			NULL,'unavailable',NULL,
			NULL,'unavailable',NULL,
			NULL,'unavailable',NULL,
			NULL,'unavailable',NULL,
			NULL,'unavailable',NULL,
			NULL,'unavailable',NULL,
			NULL,'unavailable',NULL,
			NULL,'unavailable',NULL,
			NULL,'unavailable',NULL,
			NULL,$14,NULL
		)`, id, runID, item.Arm, item.Cache, mirror, item.Concurrency, item.Repetition, status,
		workerCount(success, failed), success, failed, errCode, latency, hit)
	return err
}

func workerCount(success, failed *int) *int {
	if success == nil || failed == nil {
		return nil
	}
	n := *success + *failed
	return &n
}

func (s *Service) gitBatches(ctx context.Context, runID, remote, sha, manifestPath string, cells []cell) error {
	plan, err := json.Marshal(map[string]any{"remote": remote, "sha": sha, "batches": cells})
	if err != nil {
		return err
	}
	runtime := runtimeDir(s.DataDir, runID)
	if err := os.WriteFile(filepath.Join(runtime, "git-plan.json"), plan, 0o640); err != nil {
		return err
	}
	token, err := os.ReadFile(filepath.Join(runtime, "token"))
	if err != nil {
		return err
	}
	cmd := execCommand(ctx, "python3", filepath.Join("tools", "benchmark_harness", "harness.py"))
	cmd.Dir = moduleRoot()
	cmd.Env = append(os.Environ(),
		"SELENE_BENCH_TOKEN="+string(token),
		"SELENE_BENCH_RUN="+runID,
		"SELENE_BENCH_URL="+os.Getenv("SELENE_HTTP_ADDR"),
		"SELENE_BENCH_PLAN="+filepath.Join(runtime, "git-plan.json"),
		"SELENE_BENCH_MANIFEST="+manifestPath,
	)
	launchErr := releaseChild(s.DataDir, runID, cmd)
	if errors.Is(launchErr, errProcessReconciliation) {
		return launchErr
	}
	if err := s.repairRun(ctx, runID); err != nil {
		return err
	}
	if err := s.recoverHarnessResult(ctx, runID); err != nil {
		return err
	}
	if launchErr != nil {
		for _, item := range cells {
			var exists bool
			if err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM selene.benchmark_trials WHERE run_id=$1 AND arm=$2 AND cache_state=$3 AND concurrency=$4 AND repetition=$5)`, runID, item.Arm, item.Cache, item.Concurrency, item.Repetition).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				if err := s.failBatch(ctx, runID, item, Interrupted); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return nil
}

func moduleRoot() string {
	if root := os.Getenv("SELENE_MODULE_ROOT"); root != "" {
		return root
	}
	return "."
}

func (s *Service) summary(ctx context.Context, id string) map[string]any {
	var total, failed int
	_ = s.Pool.QueryRow(ctx, `SELECT count(*), COALESCE(sum(failure_count),0) FROM selene.benchmark_trials WHERE run_id=$1`, id).Scan(&total, &failed)
	return map[string]any{"trial_count": total, "failure_count": failed}
}

func (s *Service) readMetrics(id string) map[string]map[string]any {
	out := map[string]map[string]any{}
	raw, err := os.ReadFile(filepath.Join(artifactDir(s.DataDir, id), "metrics.json"))
	if err != nil || len(raw) == 0 {
		return out
	}
	var doc struct {
		Trials []map[string]any `json:"trials"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return out
	}
	for _, item := range doc.Trials {
		arm, _ := item["arm"].(string)
		cache, _ := item["cache_state"].(string)
		conc, _ := number(item["concurrency"])
		rep, _ := number(item["repetition"])
		out[trialKey(arm, cache, int32(conc), int32(rep))] = item
	}
	return out
}

func number(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	default:
		return 0, false
	}
}

func shaEqual(body []byte, hash string) bool {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]) == hash
}
