package benchmark

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"
)

func (s *Service) Recover(ctx context.Context) error {
	return s.recoverProcesses(ctx, reapRecorded)
}

func (s *Service) recoverProcesses(ctx context.Context, reap func(context.Context, string) error) error {
	if s == nil {
		return nil
	}
	if s.DataDir != "" {
		if err := reap(ctx, s.DataDir); err != nil {
			return err
		}
	}
	if s.Pool == nil {
		return nil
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
		if s.DataDir != "" {
			if err := s.repairRun(ctx, id); err != nil {
				return err
			}
			if err := s.recoverHarnessResult(ctx, id); err != nil {
				return err
			}
		}
		s.cleanupBenchmarkMirrors(id)
		if err := s.finish(ctx, id, "failed", Interrupted); err != nil {
			return err
		}
	}
	return rows.Err()
}

// The harness durably stages its actual worker results before HTTP submission.
// A lost response must neither lose those results nor append them a second time.
func (s *Service) recoverHarnessResult(ctx context.Context, runID string) error {
	body, err := os.ReadFile(filepath.Join(runtimeDir(s.DataDir, runID), "pending-result.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	token, err := os.ReadFile(filepath.Join(runtimeDir(s.DataDir, runID), "token"))
	if err != nil {
		return err
	}
	_, apiErr := s.Ingest(ctx, runID, string(token), body)
	if apiErr != nil && apiErr.Code != ResourceAlreadyExists {
		return errGit
	}
	return nil
}

func (s *Service) repairRun(ctx context.Context, runID string) error {
	runtime := runtimeDir(s.DataDir, runID)
	raw, err := os.ReadFile(filepath.Join(runtime, "staged-meta.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var meta stageMeta
	if json.Unmarshal(raw, &meta) != nil || (meta.Arm != "selene" && meta.Arm != "standard_git" && meta.Arm != "optimized_git") ||
		(meta.Cache != "cold" && meta.Cache != "warm") || meta.Concurrency < 1 || meta.Concurrency > 100 || meta.Repetition < 1 {
		return errGit
	}
	item := cell{Arm: meta.Arm, Cache: meta.Cache, Concurrency: int32(meta.Concurrency), Repetition: int32(meta.Repetition)}
	var exists bool
	err = s.Pool.QueryRow(ctx, `
		SELECT true FROM selene.benchmark_trials
		WHERE run_id=$1 AND arm=$2 AND cache_state=$3 AND concurrency=$4 AND repetition=$5`,
		runID, item.Arm, item.Cache, item.Concurrency, item.Repetition).Scan(&exists)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if exists {
		return nil
	}
	body, err := os.ReadFile(filepath.Join(runtime, "staged-batch"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	success, failed, latency := batchEvidence(body, item)
	if err != nil || !shaEqual(body, meta.Hash) || len(body) != meta.Length || success == nil {
		return s.insertTrial(ctx, runID, item, "failed", Interrupted, nil, nil, nil)
	}
	action, _, err := repairBatch(artifactDir(s.DataDir, runID), runtime)
	if err != nil {
		return err
	}
	if action == "pending" {
		// A complete, hash-verified durable stage is also recoverable if the
		// process stopped before the append. No worker is inferred from the plan.
		if err := appendVerified(artifactDir(s.DataDir, runID), runtime, body, meta.Hash); err != nil {
			return err
		}
	} else if action != "insert" {
		return s.insertTrial(ctx, runID, item, "failed", Interrupted, nil, nil, nil)
	}
	return s.insertTrial(ctx, runID, item, "succeeded", "", success, failed, latency)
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
