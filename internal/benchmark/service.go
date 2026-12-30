package benchmark

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"selene/internal/dblock"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	Pool    *pgxpool.Pool
	DataDir string
	Root    context.Context

	mu      sync.Mutex
	active  bool
	waiting []string
}

func (s *Service) Create(ctx context.Context, correlation string, body []byte) (map[string]any, *Error) {
	req, apiErr := parseCreate(body)
	if apiErr != nil {
		return nil, apiErr
	}
	if s == nil || s.Pool == nil || s.DataDir == "" {
		return nil, fail(NotPersisted, 500)
	}
	cfg, apiErr := s.loadConfig(ctx, req.configurationID)
	if apiErr != nil {
		return nil, apiErr
	}
	if cfg.datasetID != req.datasetID {
		return nil, fail(InvalidRequestBody, 400)
	}
	if apiErr := admit(cfg); apiErr != nil {
		return nil, apiErr
	}
	repo, kind, pin, apiErr := s.loadDataset(ctx, req.datasetID)
	if apiErr != nil {
		return nil, apiErr
	}
	if kind != "public_repository" || repo == "" {
		return nil, fail(CacheNotReady, 409)
	}
	if pin != nil && *pin != "" && *pin != req.sha {
		return nil, fail(InvalidCommitSHA, 400)
	}
	remote, apiErr := s.loadRemote(ctx, repo)
	if apiErr != nil {
		return nil, apiErr
	}
	if contains(cfg.caches, "warm") && contains(cfg.arms, "selene") {
		mirror := filepath.Join(s.DataDir, "repos", repo+".git")
		if !commitExists(ctx, mirror, req.sha) {
			return nil, fail(CacheNotReady, 409)
		}
	}
	runID, opID, err := newIDs()
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	token, err := newToken()
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	plan := planned(cfg)
	raw, err := json.MarshalIndent(map[string]any{
		"configuration_id": cfg.id, "preset": cfg.preset, "protocol": cfg.protocol,
		"arms": cfg.arms, "cache_states": cfg.caches, "concurrencies": cfg.conc,
		"repetitions": cfg.reps, "scope": cfg.scope, "dataset_id": req.datasetID,
		"repository_id": repo, "remote": remote, "commit_sha": req.sha, "name": req.name,
		"planned_order": plan, "optimized_git_flags": cfg.flags,
		"baseline_cache_note": "standard_git and optimized_git cold and warm both use a fresh clone. page_cache_state is unknown.",
		"host":                readHost(s.DataDir),
	}, "", "  ")
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	dir := artifactDir(s.DataDir, runID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	if err := atomicWrite(dir, "config.json", append(raw, '\n')); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	for _, name := range []string{"workers.jsonl", "metrics.json", "summary.json", "README.md"} {
		if err := atomicWrite(dir, name, []byte{}); err != nil && !os.IsExist(err) {
			return nil, fail(NotPersisted, 500)
		}
	}
	if err := os.MkdirAll(runtimeDir(s.DataDir, runID), 0o750); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir(s.DataDir, runID), "token"), []byte(token), 0o600); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.benchmark_runs
			(id, configuration_id, dataset_id, commit_sha, name, status, preset, started_at)
		VALUES ($1,$2,$3,$4,$5,'accepted',$6,NULL)`,
		runID, req.configurationID, req.datasetID, req.sha, req.name, cfg.preset); err != nil {
		return nil, mapDB(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO selene.operations
			(id, type, status, benchmark_run_id, correlation_id, started_at)
		VALUES ($1,'benchmark_run','accepted',$2,$3,NULL)`,
		opID, runID, correlation); err != nil {
		return nil, mapDB(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	s.enqueue(runID)
	return map[string]any{
		"operation_id": opID, "benchmark_run_id": runID, "status": "accepted", "correlation_id": correlation,
	}, nil
}

func (s *Service) enqueue(runID string) {
	s.mu.Lock()
	s.waiting = append(s.waiting, runID)
	start := !s.active
	if start {
		s.active = true
	}
	s.mu.Unlock()
	if start {
		go s.loop()
	}
}

func (s *Service) loop() {
	for {
		s.mu.Lock()
		if len(s.waiting) == 0 {
			s.active = false
			s.mu.Unlock()
			return
		}
		id := s.waiting[0]
		s.waiting = s.waiting[1:]
		s.mu.Unlock()
		root := s.Root
		if root == nil {
			root = context.Background()
		}
		s.execute(root, id)
	}
}

func (s *Service) execute(ctx context.Context, runID string) {
	if err := s.mark(ctx, runID, "running"); err != nil {
		return
	}
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		_ = s.finish(ctx, runID, "failed", Interrupted)
		return
	}
	repo := s.repositoryOf(ctx, runID)
	held := false
	if repo != "" {
		if err := dblock.LockExclusive(ctx, conn, dblock.CheckoutClass, repo); err != nil {
			dblock.Release(conn)
			_ = s.finish(ctx, runID, "failed", Interrupted)
			return
		}
		held = true
	}
	defer func() {
		if held {
			_ = dblock.UnlockExclusive(context.Background(), conn, dblock.CheckoutClass, repo)
		}
		dblock.Release(conn)
	}()
	if err := s.runCells(ctx, runID); err != nil {
		if errors.Is(err, errProcessReconciliation) {
			log.Printf("benchmark process requires reconciliation")
			return // Do not mark failed while managed processes may still execute.
		}
		log.Printf("benchmark run failed: %s", publicError(err))
		_ = s.finish(ctx, runID, "failed", Interrupted)
		return
	}
	var have int
	_ = s.Pool.QueryRow(ctx, `SELECT count(*) FROM selene.benchmark_trials WHERE run_id=$1`, runID).Scan(&have)
	raw, err := os.ReadFile(filepath.Join(artifactDir(s.DataDir, runID), "config.json"))
	want := 0
	if err == nil {
		var doc struct {
			Plan []cell `json:"planned_order"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			want = len(doc.Plan)
		}
	}
	if want == 0 || have != want {
		_ = s.finish(ctx, runID, "failed", Interrupted)
		return
	}
	_ = s.finish(ctx, runID, "succeeded", "")
}

func admit(cfg configRow) *Error {
	if cfg.cpu != nil || cfg.memory != nil || cfg.disk != nil || cfg.net != nil {
		return fail(InvalidRequestBody, 400)
	}
	allowed := map[int32]struct{}{1: {}, 5: {}, 10: {}}
	for _, n := range cfg.conc {
		if _, ok := allowed[n]; !ok {
			return fail(ConcurrencyNotAdmitted, 400)
		}
	}
	return nil
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func newIDs() (string, string, error) {
	a, err := newToken()
	if err != nil {
		return "", "", err
	}
	b, err := newToken()
	if err != nil {
		return "", "", err
	}
	return uuidFrom(a), uuidFrom(b), nil
}

func uuidFrom(hex32 string) string {
	raw := hex32
	if len(raw) < 32 {
		raw = raw + "00000000000000000000000000000000"
	}
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32]
}

func newToken() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return hexEncode(buf[:]), nil
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0x0f]
	}
	return string(out)
}

func tokenEqual(got, want string) bool {
	sumA := sha256.Sum256([]byte(got))
	sumB := sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(sumA[:], sumB[:]) == 1
}

func mapDB(err error) *Error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return fail(ResourceAlreadyExists, 409)
	}
	if errors.As(err, &pg) && pg.Code == "23503" {
		return fail(NotFound, 404)
	}
	return fail(NotPersisted, 500)
}

func (s *Service) mark(ctx context.Context, runID, status string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	started := any(nil)
	if status == "running" {
		started = time.Now().UTC()
	}
	if _, err := tx.Exec(ctx, `UPDATE selene.benchmark_runs SET status=$2, started_at=COALESCE(started_at,$3) WHERE id=$1 AND status='accepted'`, runID, status, started); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE selene.operations SET status=$2, started_at=COALESCE(started_at,$3) WHERE benchmark_run_id=$1 AND status='accepted'`, runID, status, started); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) finish(ctx context.Context, runID, status, code string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var failures *int
	if status == "succeeded" {
		var n int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(failure_count),0) FROM selene.benchmark_trials WHERE run_id=$1`, runID).Scan(&n); err != nil {
			return err
		}
		failures = &n
	}
	if _, err := tx.Exec(ctx, `UPDATE selene.benchmark_runs SET status=$2, completed_at=now(), failure_count=$3 WHERE id=$1`, runID, status, failures); err != nil {
		return err
	}
	if status == "failed" {
		if _, err := tx.Exec(ctx, `UPDATE selene.operations SET status='failed', finished_at=now(), error_code=$2, error_message=$2 WHERE benchmark_run_id=$1 AND status IN ('accepted','running')`, runID, code); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE selene.operations SET status='succeeded', finished_at=now() WHERE benchmark_run_id=$1 AND status='running'`, runID); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.writeReports(ctx, runID, status)
	return nil
}

func (s *Service) writeReports(ctx context.Context, runID, status string) {
	rows, err := s.Pool.Query(ctx, `
		SELECT arm, cache_state, concurrency, repetition, status,
		       worker_count, success_count, failure_count,
		       provisioning_latency_ms, provisioning_latency_ms_state, provisioning_latency_ms_source,
		       upstream_bytes_sent, upstream_bytes_received,
		       cache_hit_rate, cache_hit_rate_state
		FROM selene.benchmark_trials
		WHERE run_id=$1
		ORDER BY repetition, cache_state, concurrency, arm`, runID)
	if err != nil {
		return
	}
	defer rows.Close()
	trials := []map[string]any{}
	for rows.Next() {
		var arm, cache, trialStatus, latencyState, hitState string
		var conc, rep int
		var workers, success, failed *int
		var latency, sent, received *int64
		var latencySource *string
		var hit *float64
		if err := rows.Scan(&arm, &cache, &conc, &rep, &trialStatus, &workers, &success, &failed, &latency, &latencyState, &latencySource, &sent, &received, &hit, &hitState); err != nil {
			return
		}
		item := map[string]any{
			"arm": arm, "cache_state": cache, "concurrency": conc, "repetition": rep, "status": trialStatus,
			"worker_count": workers, "success_count": success, "failure_count": failed,
			"provisioning_latency_ms": latency, "provisioning_latency_ms_state": latencyState, "provisioning_latency_ms_source": latencySource,
			"upstream_bytes_sent": sent, "upstream_bytes_received": received,
			"cache_hit_rate": hit, "cache_hit_rate_state": hitState,
			"page_cache_state": "unknown",
		}
		var durations []int64
		if trialStatus == "succeeded" && workers != nil && *workers == conc {
			durations = s.workerDurations(runID, arm, cache, conc, rep)
		}
		for key, value := range trialMeasures(durations, success, s.readMetrics(runID)[trialKey(arm, cache, int32(conc), int32(rep))]) {
			item[key] = value
		}
		trials = append(trials, item)
	}
	if rows.Err() != nil {
		return
	}
	raw, err := json.MarshalIndent(map[string]any{
		"status":           status,
		"page_cache_note":  "cold and warm are benchmark cache-state labels. page_cache_state is unknown. They are not a measurement of the OS page cache.",
		"measurement_note": "sum_worker_interval_ms is the sum of per-worker monotonic durations. average_worker_ms and median_worker_ms describe those same durations. workspace_batch_ms runs from the launch barrier until the last worker finishes and excludes directory preparation. workspace_batch_throughput_per_second is successful workers divided by workspace_batch_ms. cold_end_to_end_throughput_per_second is successful workers divided by mirror population plus workspace_batch_ms. batch_prepare_ms is not included in either throughput. The trial column provisioning_latency_ms stores the summed worker interval in whole milliseconds and is not batch throughput. Git cold and warm both clone from the remote. page_cache_state is unknown.",
		"trials":           trials,
	}, "", "  ")
	if err != nil {
		return
	}
	_ = atomicWrite(artifactDir(s.DataDir, runID), "summary.json", append(raw, '\n'))
	var configID, dataset, sha string
	_ = s.Pool.QueryRow(ctx, `SELECT configuration_id, dataset_id, commit_sha FROM selene.benchmark_runs WHERE id=$1`, runID).Scan(&configID, &dataset, &sha)
	readme := "Selene benchmark run " + runID + "\n\n" +
		"Status: " + status + "\n" +
		"Configuration: " + configID + "\n" +
		"Dataset: " + dataset + "\n" +
		"Commit: " + sha + "\n\n" +
		"Reproduce with POST /api/v1/benchmarks using that configuration, dataset, and commit.\n" +
		"Git arms run: python3 tools/benchmark_harness/harness.py\n" +
		"Optimized Git adds: --filter=blob:none\n" +
		"Selene cold populates a temporary mirror for the pinned commit. Selene warm checks out the shared mirror.\n" +
		"Batch throughput uses the barrier-to-last-worker wall interval. Summed worker time is reported separately.\n" +
		"Cold end-to-end time is mirror population plus that batch interval. Directory preparation is separate.\n" +
		"Baseline cold and warm labels do not mean the OS page cache was dropped. page_cache_state is unknown.\n"
	_ = atomicWrite(artifactDir(s.DataDir, runID), "README.md", []byte(readme))
}

func trialMeasures(durs []int64, success *int, metrics map[string]any) map[string]any {
	out := map[string]any{
		"sum_worker_interval_ms":                nil,
		"average_worker_ms":                     nil,
		"median_worker_ms":                      nil,
		"batch_prepare_ms":                      nil,
		"workspace_batch_ms":                    nil,
		"workspace_batch_throughput_per_second": nil,
		"mirror_population_ms":                  nil,
		"cold_total_ms":                         nil,
		"cold_end_to_end_throughput_per_second": nil,
	}
	if len(durs) > 0 {
		var sum float64
		for _, d := range durs {
			sum += float64(d)
		}
		out["sum_worker_interval_ms"] = float64(sum) / 1e6
		out["average_worker_ms"] = float64(sum) / float64(len(durs)) / 1e6
		out["median_worker_ms"] = medianNS(durs) / 1e6
	}
	if prep, ok := metricNS(metrics, "batch_prepare_ns"); ok {
		out["batch_prepare_ms"] = float64(prep) / 1e6
	}
	batch, okBatch := metricNS(metrics, "workspace_batch_ns")
	if okBatch {
		out["workspace_batch_ms"] = float64(batch) / 1e6
		if batch > 0 && success != nil {
			out["workspace_batch_throughput_per_second"] = float64(*success) / (float64(batch) / 1e9)
			out["workspace_batch_throughput_source"] = "batch_wall"
		}
	}
	if population, ok := metricNS(metrics, "mirror_population_ns"); ok {
		out["mirror_population_ms"] = float64(population) / 1e6
	}
	if total, ok := metricNS(metrics, "cold_total_ns"); ok && total > 0 && success != nil {
		out["cold_total_ms"] = float64(total) / 1e6
		out["cold_end_to_end_throughput_per_second"] = float64(*success) / (float64(total) / 1e9)
		out["cold_end_to_end_throughput_per_second_source"] = "mirror_population_plus_workspace_batch"
	}
	return out
}

func medianNS(durs []int64) float64 {
	ordered := append([]int64(nil), durs...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	n := len(ordered)
	if n%2 == 1 {
		return float64(ordered[n/2])
	}
	return float64(ordered[n/2-1])/2 + float64(ordered[n/2])/2
}

func metricNS(metrics map[string]any, key string) (int64, bool) {
	if metrics == nil {
		return 0, false
	}
	switch n := metrics[key].(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

func (s *Service) workerDurations(runID, arm, cache string, conc, rep int) []int64 {
	raw, err := os.ReadFile(filepath.Join(artifactDir(s.DataDir, runID), "workers.jsonl"))
	if err != nil {
		return nil
	}
	var out []int64
	seen := map[int]bool{}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var row workerEvidence
		if json.Unmarshal(line, &row) != nil {
			continue
		}
		if row.Arm != arm || row.Cache != cache || row.Concurrency != conc || row.Repetition != rep {
			continue
		}
		if row.Index == nil || *row.Index < 0 || *row.Index >= conc || seen[*row.Index] {
			return nil
		}
		seen[*row.Index] = true
		if ns := row.duration(); ns != nil {
			out = append(out, *ns)
		} else {
			return nil
		}
	}
	if len(out) != conc {
		return nil
	}
	return out
}

func (s *Service) repositoryOf(ctx context.Context, runID string) string {
	var repo string
	_ = s.Pool.QueryRow(ctx, `
		SELECT d.repository_id FROM selene.benchmark_runs r
		JOIN selene.datasets d ON d.id = r.dataset_id WHERE r.id=$1`, runID).Scan(&repo)
	return repo
}

func parsePage(pageRaw, sizeRaw string) (int, int, *Error) {
	page, size := 1, 20
	if pageRaw != "" {
		n, err := strconv.Atoi(pageRaw)
		if err != nil || n < 1 {
			return 0, 0, fail(PageOutOfRange, 400)
		}
		page = n
	}
	if sizeRaw != "" {
		n, err := strconv.Atoi(sizeRaw)
		if err != nil || n < 1 || n > 100 {
			return 0, 0, fail(PageOutOfRange, 400)
		}
		size = n
	}
	return page, size, nil
}
