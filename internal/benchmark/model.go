package benchmark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
)

type createRequest struct {
	configurationID string
	datasetID       string
	sha             string
	name            string
}

type configRow struct {
	id, preset string
	protocol   *string
	arms       []string
	caches     []string
	conc       []int32
	reps       int32
	scope      string
	datasetID  string
	flags      []string
	cpu        *int32
	memory     *int64
	disk       *int64
	net        *int64
}

type snapshot struct {
	Config     configRow `json:"configuration"`
	Remote     string    `json:"remote"`
	SHA        string    `json:"commit_sha"`
	Dataset    string    `json:"dataset_id"`
	Repository string    `json:"repository_id"`
	Name       string    `json:"name"`
	Planned    []cell    `json:"planned_order"`
	GitVersion string    `json:"git_version,omitempty"`
	Host       hostInfo  `json:"host"`
	Note       string    `json:"baseline_cache_note"`
}

type cell struct {
	Arm         string `json:"arm"`
	Cache       string `json:"cache_state"`
	Concurrency int32  `json:"concurrency"`
	Repetition  int32  `json:"repetition"`
}

type hostInfo struct {
	CPUs     *int   `json:"cpus"`
	Memory   *int64 `json:"memory_bytes"`
	FreeDisk *int64 `json:"free_disk_bytes"`
}

func parseCreate(body []byte) (createRequest, *Error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return createRequest{}, fail(InvalidRequestBody, 400)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var raw map[string]json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return createRequest{}, fail(InvalidRequestBody, 400)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return createRequest{}, fail(InvalidRequestBody, 400)
	}
	for _, key := range []string{"access_token", "credential", "authorization"} {
		if _, ok := raw[key]; ok {
			return createRequest{}, fail("credentials_not_accepted", 400)
		}
	}
	allowed := map[string]struct{}{"configuration_id": {}, "dataset_id": {}, "commit_sha": {}, "name": {}}
	for key := range raw {
		if _, ok := allowed[key]; !ok {
			return createRequest{}, fail("unknown_field", 400)
		}
	}
	cfg, ok := jsonText(raw["configuration_id"])
	ds, ok2 := jsonText(raw["dataset_id"])
	sha, ok3 := jsonText(raw["commit_sha"])
	if !ok || !ok2 || !ok3 || !fullSHA(sha) {
		if ok && ok2 && !ok3 {
			return createRequest{}, fail(InvalidRequestBody, 400)
		}
		if ok && ok2 && !fullSHA(sha) && sha != "" {
			return createRequest{}, fail(InvalidCommitSHA, 400)
		}
		return createRequest{}, fail(InvalidRequestBody, 400)
	}
	name, _ := jsonText(raw["name"])
	if name == "" {
		name = cfg
	}
	return createRequest{configurationID: cfg, datasetID: ds, sha: sha, name: name}, nil
}

func jsonText(raw json.RawMessage) (string, bool) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil || s == "" {
		return "", false
	}
	return s, true
}

func fullSHA(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

func (s *Service) loadConfig(ctx context.Context, id string) (configRow, *Error) {
	var row configRow
	var flags []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT id, preset, protocol, arms, concurrencies, cache_states, repetitions, scope,
		       dataset_id, optimized_git_flags, cpu_count, memory_bytes, disk_bytes, network_bps
		FROM selene.benchmark_configurations WHERE id=$1`, id).Scan(
		&row.id, &row.preset, &row.protocol, &row.arms, &row.conc, &row.caches, &row.reps, &row.scope,
		&row.datasetID, &flags, &row.cpu, &row.memory, &row.disk, &row.net)
	if errors.Is(err, pgx.ErrNoRows) {
		return configRow{}, fail(NotFound, 404)
	}
	if err != nil {
		return configRow{}, fail(NotPersisted, 500)
	}
	_ = json.Unmarshal(flags, &row.flags)
	return row, nil
}

func (s *Service) loadDataset(ctx context.Context, id string) (string, string, *string, *Error) {
	var kind string
	var repo, pin *string
	err := s.Pool.QueryRow(ctx, `SELECT kind, repository_id, commit_sha FROM selene.datasets WHERE id=$1`, id).Scan(&kind, &repo, &pin)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil, fail(NotFound, 404)
	}
	if err != nil {
		return "", "", nil, fail(NotPersisted, 500)
	}
	if repo == nil {
		return "", kind, pin, nil
	}
	return *repo, kind, pin, nil
}

func (s *Service) loadRemote(ctx context.Context, id string) (string, *Error) {
	var url string
	err := s.Pool.QueryRow(ctx, `SELECT remote_url FROM selene.repositories WHERE id=$1`, id).Scan(&url)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fail(NotFound, 404)
	}
	if err != nil {
		return "", fail(NotPersisted, 500)
	}
	return url, nil
}

func planned(cfg configRow) []cell {
	var out []cell
	for rep := int32(1); rep <= cfg.reps; rep++ {
		for _, cache := range cfg.caches {
			for _, n := range cfg.conc {
				for i := range cfg.arms {
					arm := cfg.arms[(int(rep)+i)%len(cfg.arms)]
					out = append(out, cell{Arm: arm, Cache: cache, Concurrency: n, Repetition: rep})
				}
			}
		}
	}
	return out
}

func (s *Service) Get(ctx context.Context, id, correlation string) (map[string]any, *Error) {
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	var status, preset, sha, dataset, name string
	var started, completed *time.Time
	var failures *int
	var configID string
	err := s.Pool.QueryRow(ctx, `
		SELECT configuration_id, dataset_id, commit_sha, name, status, preset, started_at, completed_at, failure_count
		FROM selene.benchmark_runs WHERE id=$1`, id).Scan(&configID, &dataset, &sha, &name, &status, &preset, &started, &completed, &failures)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fail(NotFound, 404)
	}
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	return map[string]any{
		"id": id, "name": name, "status": status, "preset": preset, "dataset_id": dataset,
		"commit_sha": sha, "configuration_id": configID, "started_at": started, "completed_at": completed,
		"failure_count": failures, "summary": s.summary(ctx, id), "correlation_id": correlation,
	}, nil
}

func (s *Service) Trials(ctx context.Context, id, correlation, pageRaw, sizeRaw string) (map[string]any, *Error) {
	page, size, apiErr := parsePage(pageRaw, sizeRaw)
	if apiErr != nil {
		return nil, apiErr
	}
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	var total int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM selene.benchmark_trials WHERE run_id=$1`, id).Scan(&total); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	if total == 0 {
		var exists bool
		_ = s.Pool.QueryRow(ctx, `SELECT true FROM selene.benchmark_runs WHERE id=$1`, id).Scan(&exists)
		if !exists {
			return nil, fail(NotFound, 404)
		}
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, arm, cache_state, concurrency, repetition, status, success_count, failure_count,
		       provisioning_latency_ms, error_code
		FROM selene.benchmark_trials WHERE run_id=$1
		ORDER BY repetition, cache_state, concurrency, arm
		LIMIT $2 OFFSET $3`, id, size, (page-1)*size)
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	defer rows.Close()
	metrics := s.readMetrics(id)
	data := []any{}
	index := (page-1)*size + 1
	for rows.Next() {
		var tid, arm, cache, status string
		var conc, rep int32
		var success, failed *int
		var latency *int64
		var code *string
		if err := rows.Scan(&tid, &arm, &cache, &conc, &rep, &status, &success, &failed, &latency, &code); err != nil {
			return nil, fail(NotPersisted, 500)
		}
		item := map[string]any{
			"id": tid, "run_id": id, "trial_index": index, "arm": arm, "cache_state": cache,
			"concurrency": conc, "repetition": rep, "status": status, "success_count": success,
			"failure_count": failed, "provisioning_latency_ms": latency, "error_code": code,
			"correlation_id": correlation,
		}
		if extra, ok := metrics[trialKey(arm, cache, conc, rep)]; ok {
			for k, v := range extra {
				item[k] = v
			}
		}
		data = append(data, item)
		index++
	}
	return map[string]any{"page": page, "page_size": size, "total": total, "data": data, "correlation_id": correlation}, nil
}

func trialKey(arm, cache string, conc, rep int32) string {
	return arm + "/" + cache + "/" + jsonNumber(int(conc)) + "/" + jsonNumber(int(rep))
}
