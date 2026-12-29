package registry

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	Pool *pgxpool.Pool
}

func (s *Service) CreateDataset(ctx context.Context, correlation string, body []byte) (map[string]any, *Error) {
	req, apiErr := parseDataset(body)
	if apiErr != nil {
		return nil, apiErr
	}
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	defer tx.Rollback(ctx)
	if req.repositoryID != nil {
		if apiErr := requireRepository(ctx, tx, *req.repositoryID); apiErr != nil {
			return nil, apiErr
		}
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO selene.datasets (id, kind, name, repository_id, commit_sha, generator)
		VALUES ($1, $2, $3, $4, NULL, $5::jsonb)`,
		req.id, req.kind, req.name, req.repositoryID, req.generator)
	if err != nil {
		return nil, mapWrite(err, "datasets_pkey")
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapWrite(err, "datasets_pkey")
	}
	return datasetBody(req.id, req.kind, req.name, req.repositoryID, rawGenerator(req.generator), correlation), nil
}

func (s *Service) GetDataset(ctx context.Context, id, correlation string) (map[string]any, *Error) {
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	if !validID(id) {
		return nil, fail(NotFound, 404)
	}
	var kind, name string
	var repo *string
	var generator []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT kind, name, repository_id, generator
		FROM selene.datasets WHERE id = $1`, id).Scan(&kind, &name, &repo, &generator)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fail(NotFound, 404)
	}
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	return datasetBody(id, kind, name, repo, generator, correlation), nil
}

func (s *Service) ListDatasets(ctx context.Context, correlation, pageRaw, sizeRaw string) (map[string]any, *Error) {
	page, size, apiErr := pageBounds(pageRaw, sizeRaw)
	if apiErr != nil {
		return nil, apiErr
	}
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	var total int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM selene.datasets`).Scan(&total); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	if apiErr := pageRange(page, size, total); apiErr != nil {
		return nil, apiErr
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, kind, name, repository_id, generator
		FROM selene.datasets ORDER BY id LIMIT $1 OFFSET $2`, size, (page-1)*size)
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	defer rows.Close()
	data := []any{}
	for rows.Next() {
		var id, kind, name string
		var repo *string
		var generator []byte
		if err := rows.Scan(&id, &kind, &name, &repo, &generator); err != nil {
			return nil, fail(NotPersisted, 500)
		}
		data = append(data, datasetBody(id, kind, name, repo, generator, correlation))
	}
	if err := rows.Err(); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	return pageBody(page, size, total, data, correlation), nil
}

func (s *Service) CreateConfiguration(ctx context.Context, correlation string, body []byte) (map[string]any, *Error) {
	req, apiErr := parseConfiguration(body)
	if apiErr != nil {
		return nil, apiErr
	}
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	defer tx.Rollback(ctx)
	kind, apiErr := datasetKind(ctx, tx, req.datasetID)
	if apiErr != nil {
		return nil, apiErr
	}
	if kind == "synthetic" && req.seed == nil {
		return nil, fail(InvalidRequestBody, 400)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO selene.benchmark_configurations (
			id, preset, protocol, arms, concurrencies, cache_states, repetitions, scope,
			dataset_id, commit_sha, seed, optimized_git_flags
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, NULL, $10, $11::jsonb
		)`,
		req.id, req.preset, req.protocol, req.arms, req.conc, req.caches, req.reps, req.scope,
		req.datasetID, req.seed, req.flagsJSON)
	if err != nil {
		return nil, mapWrite(err, "benchmark_configurations_pkey")
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapWrite(err, "benchmark_configurations_pkey")
	}
	return configurationBody(req, correlation), nil
}

func (s *Service) GetConfiguration(ctx context.Context, id, correlation string) (map[string]any, *Error) {
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	if !validID(id) {
		return nil, fail(NotFound, 404)
	}
	return s.scanConfiguration(ctx, id, correlation)
}

func (s *Service) scanConfiguration(ctx context.Context, id, correlation string) (map[string]any, *Error) {
	var preset, scope, datasetID string
	var protocol *string
	var arms, caches []string
	var conc []int32
	var reps int32
	var seed *int32
	var flags []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT preset, protocol, arms, concurrencies, cache_states, repetitions, scope,
		       dataset_id, seed, optimized_git_flags
		FROM selene.benchmark_configurations WHERE id = $1`, id).Scan(
		&preset, &protocol, &arms, &conc, &caches, &reps, &scope, &datasetID, &seed, &flags)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fail(NotFound, 404)
	}
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	parsed, apiErr := decodeFlags(flags)
	if apiErr != nil {
		return nil, apiErr
	}
	return configurationResponse(id, preset, protocol, arms, conc, caches, reps, scope, datasetID, seed, parsed, correlation), nil
}

func (s *Service) ListConfigurations(ctx context.Context, correlation, pageRaw, sizeRaw string) (map[string]any, *Error) {
	page, size, apiErr := pageBounds(pageRaw, sizeRaw)
	if apiErr != nil {
		return nil, apiErr
	}
	if s == nil || s.Pool == nil {
		return nil, fail(NotPersisted, 500)
	}
	var total int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM selene.benchmark_configurations`).Scan(&total); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	if apiErr := pageRange(page, size, total); apiErr != nil {
		return nil, apiErr
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id FROM selene.benchmark_configurations ORDER BY id LIMIT $1 OFFSET $2`, size, (page-1)*size)
	if err != nil {
		return nil, fail(NotPersisted, 500)
	}
	defer rows.Close()
	data := []any{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fail(NotPersisted, 500)
		}
		item, apiErr := s.scanConfiguration(ctx, id, correlation)
		if apiErr != nil {
			return nil, apiErr
		}
		data = append(data, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	return pageBody(page, size, total, data, correlation), nil
}

func requireRepository(ctx context.Context, tx pgx.Tx, id string) *Error {
	var found bool
	err := tx.QueryRow(ctx, `SELECT true FROM selene.repositories WHERE id = $1`, id).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(NotFound, 404)
	}
	if err != nil {
		return fail(NotPersisted, 500)
	}
	return nil
}

func datasetKind(ctx context.Context, tx pgx.Tx, id string) (string, *Error) {
	var kind string
	err := tx.QueryRow(ctx, `SELECT kind FROM selene.datasets WHERE id = $1`, id).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fail(NotFound, 404)
	}
	if err != nil {
		return "", fail(NotPersisted, 500)
	}
	return kind, nil
}

func mapWrite(err error, primaryKey string) *Error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			if pgErr.ConstraintName == primaryKey {
				return fail(ResourceAlreadyExists, 409)
			}
			return fail(NotPersisted, 500)
		case "23503":
			return fail(NotFound, 404)
		case "23514":
			return fail(InvalidRequestBody, 400)
		}
	}
	return fail(NotPersisted, 500)
}

func datasetBody(id, kind, name string, repo *string, generator []byte, correlation string) map[string]any {
	var gen any
	if len(generator) > 0 {
		gen = json.RawMessage(generator)
	}
	return map[string]any{
		"id": id, "kind": kind, "name": name, "repository_id": repo,
		"commit_sha": nil, "generator": gen, "correlation_id": correlation,
	}
}

func rawGenerator(text *string) []byte {
	if text == nil {
		return nil
	}
	return []byte(*text)
}

func configurationBody(req configurationRequest, correlation string) map[string]any {
	return configurationResponse(req.id, req.preset, req.protocol, req.arms, req.conc, req.caches, req.reps, req.scope, req.datasetID, req.seed, req.flags, correlation)
}

func configurationResponse(id, preset string, protocol *string, arms []string, conc []int32, caches []string, reps int32, scope, datasetID string, seed *int32, flags []string, correlation string) map[string]any {
	values := make([]int, len(conc))
	for i, value := range conc {
		values[i] = int(value)
	}
	if flags == nil {
		flags = []string{}
	}
	return map[string]any{
		"id": id, "preset": preset, "protocol": protocol, "arms": arms,
		"concurrencies": values, "cache_states": caches, "repetitions": reps,
		"scope": scope, "dataset_id": datasetID, "commit_sha": nil, "seed": seed,
		"optimized_git_flags": flags, "correlation_id": correlation,
	}
}

func decodeFlags(raw []byte) ([]string, *Error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	var flags []string
	if err := json.Unmarshal(raw, &flags); err != nil {
		return nil, fail(NotPersisted, 500)
	}
	if flags == nil {
		flags = []string{}
	}
	return flags, nil
}

func pageBounds(pageRaw, sizeRaw string) (int, int, *Error) {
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

func pageRange(page, size, total int) *Error {
	if (page-1)*size > total && total > 0 {
		return fail(PageOutOfRange, 400)
	}
	return nil
}

func pageBody(page, size, total int, data []any, correlation string) map[string]any {
	return map[string]any{
		"page": page, "page_size": size, "total": total, "data": data, "correlation_id": correlation,
	}
}
