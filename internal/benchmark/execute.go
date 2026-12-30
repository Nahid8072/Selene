package benchmark

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"selene/internal/workspace"
)

type workerLine struct {
	Arm         string    `json:"arm"`
	Cache       string    `json:"cache_state"`
	Concurrency int       `json:"concurrency"`
	Repetition  int       `json:"repetition"`
	Index       int       `json:"worker_index"`
	Status      string    `json:"status"`
	Error       string    `json:"error_code,omitempty"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	DurationNS  *int64    `json:"duration_ns"`
}

func (s *Service) runCells(ctx context.Context, runID string) error {
	raw, err := os.ReadFile(filepath.Join(artifactDir(s.DataDir, runID), "config.json"))
	if err != nil {
		return err
	}
	var doc struct {
		Remote     string   `json:"remote"`
		SHA        string   `json:"commit_sha"`
		Repository string   `json:"repository_id"`
		Arms       []string `json:"arms"`
		Caches     []string `json:"cache_states"`
		Conc       []int32  `json:"concurrencies"`
		Reps       int32    `json:"repetitions"`
		Plan       []cell   `json:"planned_order"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	format := "sha1"
	if len(doc.SHA) == 64 {
		format = "sha256"
	}
	mirror := filepath.Join(s.DataDir, "repos", doc.Repository+".git")
	man, err := buildManifest(ctx, mirror, doc.SHA)
	if err != nil {
		return err
	}
	manPath := filepath.Join(runtimeDir(s.DataDir, runID), "manifest.json")
	if err := writeManifest(manPath, man); err != nil {
		return err
	}
	for _, item := range doc.Plan {
		if item.Arm == "selene" {
			if err := s.seleneBatch(ctx, runID, doc.Remote, doc.SHA, format, item, man); err != nil {
				return err
			}
			continue
		}
		if err := s.gitBatches(ctx, runID, doc.Remote, doc.SHA, manPath, []cell{item}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) seleneBatch(ctx context.Context, runID, remote, sha, format string, item cell, man manifest) error {
	trialName, err := newToken()
	if err != nil {
		return err
	}
	trialName = uuidFrom(trialName)
	defer s.removeTemp(runID, trialName)
	var population time.Duration
	var source string
	if item.Cache == "cold" {
		source = mirrorRoot(s.DataDir, runID, trialName)
		start := time.Now()
		if err := fetchInto(ctx, remote, source, sha, format); err != nil {
			log.Printf("benchmark cold fetch failed: %s", publicError(err))
			return s.failBatch(ctx, runID, item, Interrupted)
		}
		population = time.Since(start)
	} else {
		source = filepath.Join(s.DataDir, "repos", s.repositoryOf(ctx, runID)+".git")
		if !commitExists(ctx, source, sha) {
			return s.failBatch(ctx, runID, item, CacheNotReady)
		}
	}
	prepStart := time.Now()
	workers := int(item.Concurrency)
	release := make(chan struct{})
	var arrived int32
	var batchStart time.Time
	type finished struct {
		line workerLine
		end  time.Time
	}
	errCh := make(chan finished, workers)
	for i := 0; i < workers; i++ {
		n := i
		go func() {
			ws := filepath.Join(s.DataDir, "benchmark-mirrors", runID, trialName+"-ws-"+jsonNumber(n))
			_ = os.MkdirAll(ws, 0o750)
			if atomic.AddInt32(&arrived, 1) == int32(workers) {
				batchStart = time.Now()
				close(release)
			}
			<-release
			began := time.Now()
			err := workspace.CheckoutDetached(ctx, ws, filepath.Join(source, "objects"), format, sha)
			ended := time.Now() // Verification is outside the provisioning interval.
			verificationErr := verifyWorkspace(ws, man)
			line := workerLine{Arm: item.Arm, Cache: item.Cache, Concurrency: int(item.Concurrency), Repetition: int(item.Repetition), Index: n, Start: began, Status: "succeeded"}
			if err != nil {
				line.Status = "failed"
				line.Error = HeadMismatch
			} else if verificationErr != nil {
				line.Status = "failed"
				line.Error = ContentMismatch
			}
			line.End = ended
			duration := ended.Sub(began).Nanoseconds()
			line.DurationNS = &duration
			errCh <- finished{line: line, end: ended}
		}()
	}
	lines := make([]workerLine, 0, workers)
	var last time.Time
	for i := 0; i < workers; i++ {
		done := <-errCh
		lines = append(lines, done.line)
		if done.end.After(last) {
			last = done.end
		}
	}
	prepare := batchStart.Sub(prepStart)
	batch := last.Sub(batchStart)
	s.recordMetrics(runID, item, prepare, population, batch)
	return s.storeLines(ctx, runID, item, lines)
}

func (s *Service) failBatch(ctx context.Context, runID string, item cell, code string) error {
	return s.insertTrial(ctx, runID, item, "failed", code, nil, nil, nil)
}

func publicError(err error) string {
	if err == nil {
		return ""
	}
	var kept []string
	for _, field := range strings.Fields(err.Error()) {
		if strings.HasPrefix(field, "/") || strings.Contains(field, `\`) {
			continue
		}
		kept = append(kept, field)
	}
	return strings.Join(kept, " ")
}

func (s *Service) recordMetrics(runID string, item cell, prepare, population, batch time.Duration) {
	if prepare <= 0 && population <= 0 && batch <= 0 {
		return
	}
	entry := map[string]any{
		"workspace_batch_ns": batch.Nanoseconds(),
		"batch_prepare_ns":   prepare.Nanoseconds(),
	}
	if population > 0 {
		entry["mirror_population_ns"] = population.Nanoseconds()
	}
	if population > 0 && batch > 0 {
		entry["cold_total_ns"] = population.Nanoseconds() + batch.Nanoseconds()
	}
	s.recordMetricEntry(runID, item, entry)
}

func (s *Service) recordMetricEntry(runID string, item cell, entry map[string]any) {
	if len(entry) == 0 {
		return
	}
	path := filepath.Join(artifactDir(s.DataDir, runID), "metrics.json")
	var doc struct {
		Trials []map[string]any `json:"trials"`
	}
	if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &doc)
	}
	entry["arm"], entry["cache_state"] = item.Arm, item.Cache
	entry["concurrency"], entry["repetition"] = item.Concurrency, item.Repetition
	// A retry after an append/persistence failure replaces the same batch's
	// actual measurements instead of creating duplicate metric records.
	kept := doc.Trials[:0]
	for _, prior := range doc.Trials {
		conc, _ := number(prior["concurrency"])
		rep, _ := number(prior["repetition"])
		if prior["arm"] != item.Arm || prior["cache_state"] != item.Cache || conc != int(item.Concurrency) || rep != int(item.Repetition) {
			kept = append(kept, prior)
		}
	}
	doc.Trials = kept
	doc.Trials = append(doc.Trials, entry)
	raw, err := json.Marshal(doc)
	if err != nil {
		return
	}
	_ = atomicWrite(filepath.Join(artifactDir(s.DataDir, runID)), "metrics.json", raw)
}

func (s *Service) removeTemp(runID, trial string) {
	root := filepath.Join(s.DataDir, "benchmark-mirrors", runID)
	_ = removeOwned(root, trial+".git")
	for n := 0; n < 100; n++ {
		_ = removeOwned(root, trial+"-ws-"+jsonNumber(n))
	}
}

func (s *Service) cleanupBenchmarkMirrors(runID string) {
	root := filepath.Join(s.DataDir, "benchmark-mirrors", runID)
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".git") || strings.Contains(name, "-ws-") {
			_ = removeOwned(root, name)
		}
	}
}

func removeOwned(parent, name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return errGit
	}
	path := filepath.Join(parent, name)
	rel, err := filepath.Rel(parent, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return errGit
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(path)
	}
	if !info.IsDir() {
		return os.Remove(path)
	}
	return removeTreeNoFollow(path)
}

func removeTreeNoFollow(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			if err := os.Remove(path); err != nil {
				return err
			}
			continue
		}
		if err := removeTreeNoFollow(path); err != nil {
			return err
		}
	}
	return os.Remove(root)
}
