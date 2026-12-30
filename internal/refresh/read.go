package refresh

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// CacheEntry is the public cache row. It has no filesystem path.
type CacheEntry struct {
	RepositoryID         string     `json:"repository_id"`
	State                string     `json:"state"`
	ObjectFormat         *string    `json:"object_format"`
	ObjectCount          *int64     `json:"object_count"`
	ObjectCountSource    *string    `json:"object_count_source"`
	DiskBytes            *int64     `json:"disk_bytes"`
	DiskBytesSource      *string    `json:"disk_bytes_source"`
	LeaseCount           int        `json:"lease_count"`
	LastSuccessfulSyncAt *time.Time `json:"last_successful_sync_at"`
	LastErrorCode        *string    `json:"last_error_code"`
	Freshness            string     `json:"freshness"`
	CorrelationID        string     `json:"correlation_id"`
}

// CacheRollup is the node-local sum. Unmeasured totals stay null.
type CacheRollup struct {
	NodeID            string `json:"node_id"`
	CapacityBytes     *int64 `json:"capacity_bytes"`
	UsedBytes         *int64 `json:"used_bytes"`
	ObjectCount       *int64 `json:"object_count"`
	HitCount          *int64 `json:"hit_count"`
	MissCount         *int64 `json:"miss_count"`
	MeasurementSource string `json:"measurement_source"`
	Freshness         string `json:"freshness"`
	CorrelationID     string `json:"correlation_id"`
}

type refEntry struct {
	Name      string `json:"name"`
	CommitSHA string `json:"commit_sha"`
}

type commitEntry struct {
	CommitSHA  string     `json:"commit_sha"`
	AuthorName *string    `json:"author_name"`
	AuthoredAt *time.Time `json:"authored_at"`
	Message    *string    `json:"message"`
}

func (s *Service) GetCache(ctx context.Context, id, correlation string) (CacheEntry, *Error) {
	if !validPublicID(id) {
		return CacheEntry{}, fail(NotFound)
	}
	if s == nil || s.Pool == nil {
		return CacheEntry{}, fail(NotPersisted)
	}
	if apiErr := s.requireRepo(ctx, id); apiErr != nil {
		return CacheEntry{}, apiErr
	}
	var entry CacheEntry
	err := s.Pool.QueryRow(ctx, `
		SELECT repository_id, state, object_format, object_count, object_count_source,
		       disk_bytes, disk_bytes_source, lease_count, last_successful_sync_at, last_error_code
		FROM selene.cache_entries WHERE repository_id = $1`, id).Scan(
		&entry.RepositoryID, &entry.State, &entry.ObjectFormat, &entry.ObjectCount, &entry.ObjectCountSource,
		&entry.DiskBytes, &entry.DiskBytesSource, &entry.LeaseCount, &entry.LastSuccessfulSyncAt, &entry.LastErrorCode,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return CacheEntry{}, fail(NotFound)
	}
	if err != nil {
		return CacheEntry{}, fail(NotPersisted)
	}
	entry.Freshness = "unavailable"
	entry.CorrelationID = correlation
	return entry, nil
}

func (s *Service) Rollup(ctx context.Context, correlation string) (CacheRollup, *Error) {
	if s == nil || s.Pool == nil {
		return CacheRollup{}, fail(NotPersisted)
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT object_count, disk_bytes FROM selene.cache_entries`)
	if err != nil {
		return CacheRollup{}, fail(NotPersisted)
	}
	defer rows.Close()
	var objects, bytes int64
	countKnown := true
	bytesKnown := true
	seen := 0
	for rows.Next() {
		var count, disk *int64
		if err := rows.Scan(&count, &disk); err != nil {
			return CacheRollup{}, fail(NotPersisted)
		}
		seen++
		if count == nil {
			countKnown = false
		} else {
			objects += *count
		}
		if disk == nil {
			bytesKnown = false
		} else {
			bytes += *disk
		}
	}
	if err := rows.Err(); err != nil {
		return CacheRollup{}, fail(NotPersisted)
	}
	body := CacheRollup{
		NodeID: "node-a", MeasurementSource: "unavailable", Freshness: "unavailable",
		CorrelationID: correlation,
	}
	if seen > 0 && countKnown {
		body.ObjectCount = &objects
	}
	if seen > 0 && bytesKnown {
		body.UsedBytes = &bytes
	}
	return body, nil
}

func (s *Service) ListRefs(ctx context.Context, id, correlation, pageRaw, sizeRaw string) (map[string]any, *Error) {
	page, size, apiErr := readPage(pageRaw, sizeRaw)
	if apiErr != nil {
		return nil, apiErr
	}
	lines, apiErr := s.mirrorLines(ctx, id, "for-each-ref", "--format=%(refname)%00%(objectname)", "--sort=refname")
	if apiErr != nil {
		return nil, apiErr
	}
	refs := []refEntry{}
	for _, line := range lines {
		name, sha, ok := strings.Cut(line, "\x00")
		if !ok || !safeRef(name) || !fullSHA(sha) {
			continue
		}
		refs = append(refs, refEntry{Name: name, CommitSHA: sha})
	}
	total := len(refs)
	offset := (page - 1) * size
	if offset > total && total > 0 {
		return nil, &Error{Status: http.StatusBadRequest, Code: PageOutOfRange}
	}
	end := offset + size
	if end > total {
		end = total
	}
	data := []refEntry{}
	if offset < total {
		data = refs[offset:end]
	}
	return map[string]any{
		"page": page, "page_size": size, "total": total,
		"data": data, "correlation_id": correlation,
	}, nil
}

func (s *Service) ListCommits(ctx context.Context, id, correlation, pageRaw, sizeRaw string) (map[string]any, *Error) {
	page, size, apiErr := readPage(pageRaw, sizeRaw)
	if apiErr != nil {
		return nil, apiErr
	}
	if !validPublicID(id) {
		return nil, fail(NotFound)
	}
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted)
	}
	if apiErr = s.requireRepo(ctx, id); apiErr != nil {
		return nil, apiErr
	}
	path, present, apiErr := s.mirrorPresent(id)
	if apiErr != nil {
		return nil, apiErr
	}
	if !present {
		return map[string]any{
			"page": page, "page_size": size, "total": 0,
			"data": []commitEntry{}, "correlation_id": correlation,
		}, nil
	}
	countText, apiErr := s.git(ctx, path, "rev-list", "--count", "--all")
	if apiErr != nil {
		return nil, apiErr
	}
	total, err := strconv.Atoi(strings.TrimSpace(countText))
	if err != nil || total < 0 {
		return nil, fail(NotPersisted)
	}
	offset := (page - 1) * size
	if offset > total && total > 0 {
		return nil, &Error{Status: http.StatusBadRequest, Code: PageOutOfRange}
	}
	if total == 0 || offset >= total {
		return map[string]any{
			"page": page, "page_size": size, "total": total,
			"data": []commitEntry{}, "correlation_id": correlation,
		}, nil
	}
	logText, apiErr := s.git(ctx, path, "log", "--all", "--date-order",
		"--skip="+strconv.Itoa(offset), "--max-count="+strconv.Itoa(size),
		"--format=%H%x1f%an%x1f%aI%x1f%s")
	if apiErr != nil {
		return nil, apiErr
	}
	data := []commitEntry{}
	for _, line := range splitLines(logText) {
		parts := strings.Split(line, "\x1f")
		if len(parts) < 4 || !fullSHA(parts[0]) {
			continue
		}
		item := commitEntry{CommitSHA: parts[0]}
		if parts[1] != "" {
			name := parts[1]
			item.AuthorName = &name
		}
		if parsed, parseErr := time.Parse(time.RFC3339, parts[2]); parseErr == nil {
			item.AuthoredAt = &parsed
		}
		if parts[3] != "" {
			message := parts[3]
			item.Message = &message
		}
		data = append(data, item)
	}
	return map[string]any{
		"page": page, "page_size": size, "total": total,
		"data": data, "correlation_id": correlation,
	}, nil
}

func (s *Service) mirrorLines(ctx context.Context, id string, args ...string) ([]string, *Error) {
	if !validPublicID(id) {
		return nil, fail(NotFound)
	}
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted)
	}
	if apiErr := s.requireRepo(ctx, id); apiErr != nil {
		return nil, apiErr
	}
	path, present, apiErr := s.mirrorPresent(id)
	if apiErr != nil {
		return nil, apiErr
	}
	if !present {
		return nil, nil
	}
	text, apiErr := s.git(ctx, path, args...)
	if apiErr != nil {
		return nil, apiErr
	}
	return splitLines(text), nil
}

func (s *Service) requireRepo(ctx context.Context, id string) *Error {
	var one int
	err := s.Pool.QueryRow(ctx, `SELECT 1 FROM selene.repositories_public WHERE id = $1`, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(NotFound)
	}
	if err != nil {
		return fail(NotPersisted)
	}
	return nil
}

func (s *Service) mirrorPresent(id string) (string, bool, *Error) {
	path, apiErr := mirrorPath(s.DataDir, id)
	if apiErr != nil {
		if apiErr.Code == NotFound || apiErr.Code == PathRejected {
			return "", false, fail(NotFound)
		}
		return "", false, nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return "", false, nil
	}
	return path, true, nil
}

func (s *Service) git(ctx context.Context, path string, args ...string) (string, *Error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	full := append([]string{"--git-dir", path, "-c", "core.hooksPath=" + os.DevNull}, args...)
	out, err := gitOutput(ctx, full...)
	if err != nil {
		if ctx.Err() != nil {
			return "", &Error{Status: http.StatusInternalServerError, Code: GitTimeout}
		}
		return "", fail(NotPersisted)
	}
	return out, nil
}

func readPage(pageRaw, sizeRaw string) (int, int, *Error) {
	page := 1
	size := 20
	if pageRaw != "" {
		n, err := strconv.Atoi(pageRaw)
		if err != nil || n < 1 {
			return 0, 0, &Error{Status: http.StatusBadRequest, Code: PageOutOfRange}
		}
		page = n
	}
	if sizeRaw != "" {
		n, err := strconv.Atoi(sizeRaw)
		if err != nil || n < 1 || n > 100 {
			return 0, 0, &Error{Status: http.StatusBadRequest, Code: PageOutOfRange}
		}
		size = n
	}
	return page, size, nil
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimRight(text, "\n"), "\n")
}

func safeRef(name string) bool {
	if name == "" || strings.ContainsAny(name, "\r\n") || strings.Contains(name, "..") {
		return false
	}
	if strings.HasPrefix(name, "/") || strings.Contains(name, `\`) {
		return false
	}
	return utf8.ValidString(name)
}

func fullSHA(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func validPublicID(id string) bool {
	if id == "" || len(id) > 128 || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return false
	}
	for _, r := range id {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}
