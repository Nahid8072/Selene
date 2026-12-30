package register

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// List returns one page of public repository rows. cache_path is not selected.
func (s *Service) List(ctx context.Context, correlation, pageRaw, sizeRaw string) (map[string]any, *Error) {
	page, size, apiErr := pageBounds(pageRaw, sizeRaw)
	if apiErr != nil {
		return nil, apiErr
	}
	if s == nil || s.Pool == nil {
		return nil, failCode(NotPersisted)
	}
	var total int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM selene.repositories_public`).Scan(&total); err != nil {
		return nil, failCode(NotPersisted)
	}
	offset := (page - 1) * size
	if offset > total && total > 0 {
		return nil, failCode(PageOutOfRange)
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, remote_url, provider, default_branch, status,
		       cached_commit, created_at, updated_at, last_synced_at
		FROM selene.repositories_public
		ORDER BY created_at, id
		LIMIT $1 OFFSET $2`, size, offset)
	if err != nil {
		return nil, failCode(NotPersisted)
	}
	defer rows.Close()
	data := []Repository{}
	for rows.Next() {
		item, scanErr := scanRepository(rows, correlation)
		if scanErr != nil {
			return nil, scanErr
		}
		data = append(data, item)
	}
	if err := rows.Err(); err != nil {
		return nil, failCode(NotPersisted)
	}
	return map[string]any{
		"page": page, "page_size": size, "total": total,
		"data": data, "correlation_id": correlation,
	}, nil
}

// Get returns one public repository row. An unknown or rejected id is not_found.
func (s *Service) Get(ctx context.Context, id, correlation string) (Repository, *Error) {
	if !validPublicID(id) {
		return Repository{}, failCode(NotFound)
	}
	if s == nil || s.Pool == nil {
		return Repository{}, failCode(NotPersisted)
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, remote_url, provider, default_branch, status,
		       cached_commit, created_at, updated_at, last_synced_at
		FROM selene.repositories_public
		WHERE id = $1`, id)
	if err != nil {
		return Repository{}, failCode(NotPersisted)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Repository{}, failCode(NotPersisted)
		}
		return Repository{}, failCode(NotFound)
	}
	return scanRepository(rows, correlation)
}

func scanRepository(rows pgx.Rows, correlation string) (Repository, *Error) {
	var item Repository
	var remote string
	if err := rows.Scan(
		&item.ID, &item.Name, &remote, &item.Provider, &item.DefaultBranch, &item.Status,
		&item.CachedCommit, &item.CreatedAt, &item.UpdatedAt, &item.LastSyncedAt,
	); err != nil {
		return Repository{}, failCode(NotPersisted)
	}
	item.RemoteURL = publicRemote(remote)
	item.CorrelationID = correlation
	return item, nil
}

func publicRemote(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return ""
	}
	parsed.User = nil
	return parsed.String()
}

func pageBounds(pageRaw, sizeRaw string) (int, int, *Error) {
	page := 1
	size := 20
	if pageRaw != "" {
		n, err := strconv.Atoi(pageRaw)
		if err != nil || n < 1 {
			return 0, 0, failCode(PageOutOfRange)
		}
		page = n
	}
	if sizeRaw != "" {
		n, err := strconv.Atoi(sizeRaw)
		if err != nil || n < 1 || n > 100 {
			return 0, 0, failCode(PageOutOfRange)
		}
		size = n
	}
	return page, size, nil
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
