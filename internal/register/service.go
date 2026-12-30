package register

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"time"

	"selene/internal/remoteurl"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Service registers one repository. Lookup and Begin are injected.
// A nil Lookup cannot prove a hostname and fails closed. CheckBranch, when
// set, replaces git check-ref-format. FailEvent forces the registration
// transaction to roll back after the repository insert.
type Service struct {
	DataDir     string
	Lookup      Lookup
	Begin       func(context.Context) (pgx.Tx, error)
	Pool        *pgxpool.Pool
	CheckBranch func(context.Context, string) *Error
	FailEvent   bool
}

// Repository is the public registration record. It has no filesystem path.
type Repository struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	RemoteURL     string     `json:"remote_url"`
	Provider      string     `json:"provider"`
	DefaultBranch string     `json:"default_branch"`
	Status        string     `json:"status"`
	CachedCommit  *string    `json:"cached_commit"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	LastSyncedAt  *time.Time `json:"last_synced_at"`
	CorrelationID string     `json:"correlation_id"`
}

// Create applies D44 and, on success, commits the repository, empty cache
// entry, and repository_registered event together.
func (s *Service) Create(ctx context.Context, correlationID string, body []byte) (Repository, *Error) {
	if s == nil {
		return Repository{}, failCode(NotPersisted)
	}
	req, apiErr := parseBody(body)
	if apiErr != nil {
		return Repository{}, apiErr
	}
	if !req.hasName {
		return Repository{}, failCode(InvalidRepositoryName)
	}
	name, apiErr := normalizeName(req.name)
	if apiErr != nil {
		return Repository{}, apiErr
	}
	if !req.hasBranch {
		return Repository{}, failCode(InvalidDefaultBranch)
	}
	branch := s.CheckBranch
	if branch == nil {
		branch = checkBranch
	}
	if apiErr = branch(ctx, req.defaultBranch); apiErr != nil {
		return Repository{}, apiErr
	}
	if !req.hasRemote {
		return Repository{}, failCode(remoteurl.InvalidRemoteURL)
	}
	checked, err := remoteurl.Check(req.remoteURL)
	if err != nil {
		return Repository{}, failCode(err.Error())
	}
	id, eventID, err := newIDs()
	if err != nil {
		return Repository{}, failCode(NotPersisted)
	}
	cachePath, apiErr := mirrorPath(s.DataDir, id)
	if apiErr != nil {
		return Repository{}, apiErr
	}
	if !checked.HostIsIP {
		host, apiErr := urlHost(checked.Sanitized)
		if apiErr != nil {
			return Repository{}, apiErr
		}
		if apiErr = resolveHost(ctx, host, s.Lookup); apiErr != nil {
			return Repository{}, apiErr
		}
	}
	provider := req.provider
	if !req.hasProvider {
		provider = inferProvider(checked.Sanitized)
	}
	if s.Begin == nil {
		return Repository{}, failCode(NotPersisted)
	}
	created, updated, apiErr := s.insert(ctx, row{
		id: id, eventID: eventID, name: name, remoteURL: checked.Sanitized,
		provider: provider, branch: req.defaultBranch, cachePath: cachePath,
		correlationID: correlationID,
	})
	if apiErr != nil {
		return Repository{}, apiErr
	}
	return Repository{
		ID: id, Name: name, RemoteURL: checked.Sanitized, Provider: provider,
		DefaultBranch: req.defaultBranch, Status: "registered",
		CreatedAt: created, UpdatedAt: updated, CorrelationID: correlationID,
	}, nil
}

type row struct {
	id, eventID, name, remoteURL, provider, branch, cachePath, correlationID string
}

func (s *Service) insert(ctx context.Context, rec row) (time.Time, time.Time, *Error) {
	tx, err := s.Begin(ctx)
	if err != nil {
		return time.Time{}, time.Time{}, failCode(NotPersisted)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var created, updated time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO selene.repositories (
			id, name, remote_url, provider, default_branch, status, cache_path
		) VALUES ($1, $2, $3, $4, $5, 'registered', $6)
		RETURNING created_at, updated_at`,
		rec.id, rec.name, rec.remoteURL, rec.provider, rec.branch, rec.cachePath,
	).Scan(&created, &updated)
	if err != nil {
		return time.Time{}, time.Time{}, mapDB(err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO selene.cache_entries (
			repository_id, state, object_count, object_count_source,
			disk_bytes, disk_bytes_source, lease_count
		) VALUES ($1, 'empty', NULL, 'unavailable', NULL, 'unavailable', 0)`, rec.id)
	if err != nil {
		return time.Time{}, time.Time{}, failCode(NotPersisted)
	}
	if s.FailEvent {
		return time.Time{}, time.Time{}, failCode(NotPersisted)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO selene.operation_events (
			id, correlation_id, repository_id, event_type, attributes
		) VALUES ($1, $2, $3, 'repository_registered', '{}'::jsonb)`,
		rec.eventID, rec.correlationID, rec.id)
	if err != nil {
		return time.Time{}, time.Time{}, failCode(NotPersisted)
	}
	if err := tx.Commit(ctx); err != nil {
		return time.Time{}, time.Time{}, mapDB(err)
	}
	return created, updated, nil
}

func mapDB(err error) *Error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "repositories_remote_url_key" {
		return failCode(RepositoryAlreadyRegistered)
	}
	return failCode(NotPersisted)
}

func urlHost(sanitized string) (string, *Error) {
	u, err := url.Parse(sanitized)
	if err != nil || u.Hostname() == "" {
		return "", failCode(remoteurl.InvalidRemoteURL)
	}
	return u.Hostname(), nil
}

func inferProvider(sanitized string) string {
	u, err := url.Parse(sanitized)
	if err != nil {
		return "other"
	}
	switch u.Hostname() {
	case "github.com":
		return "github"
	case "gitlab.com":
		return "gitlab"
	default:
		return "other"
	}
}

func newIDs() (string, string, error) {
	id, err := newUUIDv4()
	if err != nil {
		return "", "", err
	}
	for i := 0; i < 3; i++ {
		eventID, err := newUUIDv4()
		if err != nil {
			return "", "", err
		}
		if eventID != id {
			return id, eventID, nil
		}
	}
	return "", "", errID
}

var errID = errString("id")

type errString string

func (e errString) Error() string { return string(e) }

func newUUIDv4() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	raw := hex.EncodeToString(buf[:])
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32], nil
}
