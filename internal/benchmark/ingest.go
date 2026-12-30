package benchmark

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"time"
)

type ingestBody struct {
	Arm             string       `json:"arm"`
	Cache           string       `json:"cache_state"`
	Concurrency     int          `json:"concurrency"`
	Repetition      int          `json:"repetition"`
	BatchDurationNS *int64       `json:"batch_duration_ns"`
	BatchPrepareNS  *int64       `json:"batch_prepare_ns"`
	Workers         []workerBody `json:"workers"`
}

type workerBody struct {
	Index      int       `json:"worker_index"`
	Status     string    `json:"status"`
	Error      string    `json:"error_code"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	DurationNS *int64    `json:"duration_ns"`
}

func (s *Service) Ingest(ctx context.Context, runID, token string, body []byte) (map[string]any, *Error) {
	if len(body) > 256*1024 {
		return nil, fail(InvalidRequestBody, 400)
	}
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	stored, err := os.ReadFile(runtimeDir(s.DataDir, runID) + "/token")
	if err != nil || !tokenEqual(token, string(bytes.TrimSpace(stored))) {
		return nil, fail(NotFound, 404)
	}
	var req ingestBody
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, fail(InvalidRequestBody, 400)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fail(InvalidRequestBody, 400)
	}
	if req.Arm != "standard_git" && req.Arm != "optimized_git" && req.Arm != "selene" {
		return nil, fail(InvalidRequestBody, 400)
	}
	if req.Cache != "cold" && req.Cache != "warm" {
		return nil, fail(InvalidRequestBody, 400)
	}
	if req.Concurrency < 1 || req.Concurrency > 100 || len(req.Workers) > 100 {
		return nil, fail(InvalidRequestBody, 400)
	}
	if len(req.Workers) != req.Concurrency {
		return nil, fail(InvalidRequestBody, 400)
	}
	if req.Repetition < 1 || req.BatchDurationNS != nil && *req.BatchDurationNS < 0 || req.BatchPrepareNS != nil && *req.BatchPrepareNS < 0 {
		return nil, fail(InvalidRequestBody, 400)
	}
	seen := map[int]struct{}{}
	lines := make([]workerLine, 0, len(req.Workers))
	for _, worker := range req.Workers {
		if worker.DurationNS != nil && *worker.DurationNS < 0 {
			return nil, fail(InvalidRequestBody, 400)
		}
		if worker.Status != "succeeded" && worker.Status != "failed" {
			return nil, fail(InvalidRequestBody, 400)
		}
		if worker.Index < 0 || worker.Index >= req.Concurrency {
			return nil, fail(InvalidRequestBody, 400)
		}
		if _, ok := seen[worker.Index]; ok {
			return nil, fail(InvalidRequestBody, 400)
		}
		seen[worker.Index] = struct{}{}
		if !worker.End.After(worker.Start) && !worker.End.Equal(worker.Start) {
			return nil, fail(InvalidRequestBody, 400)
		}
		lines = append(lines, workerLine{
			Arm: req.Arm, Cache: req.Cache, Concurrency: req.Concurrency, Repetition: req.Repetition,
			Index: worker.Index, Status: worker.Status, Error: worker.Error, Start: worker.Start, End: worker.End,
			DurationNS: worker.DurationNS,
		})
	}
	var status string
	err = s.Pool.QueryRow(ctx, `SELECT status FROM selene.benchmark_runs WHERE id=$1`, runID).Scan(&status)
	if err != nil || status != "running" {
		return nil, fail(NotFound, 404)
	}
	item := cell{Arm: req.Arm, Cache: req.Cache, Concurrency: int32(req.Concurrency), Repetition: int32(req.Repetition)}
	var exists bool
	_ = s.Pool.QueryRow(ctx, `
		SELECT true FROM selene.benchmark_trials
		WHERE run_id=$1 AND arm=$2 AND cache_state=$3 AND concurrency=$4 AND repetition=$5`,
		runID, item.Arm, item.Cache, item.Concurrency, item.Repetition).Scan(&exists)
	if exists {
		return nil, fail(ResourceAlreadyExists, 409)
	}
	measures := map[string]any{}
	if req.BatchPrepareNS != nil {
		measures["batch_prepare_ns"] = *req.BatchPrepareNS
	}
	if req.BatchDurationNS != nil {
		measures["workspace_batch_ns"] = *req.BatchDurationNS
	}
	s.recordMetricEntry(runID, item, measures)
	if err := s.storeLines(ctx, runID, item, lines); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	return map[string]any{"status": "succeeded"}, nil
}
