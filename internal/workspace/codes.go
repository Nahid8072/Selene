package workspace

import "net/http"

const (
	InvalidRequestBody     = "invalid_request_body"
	UnknownField           = "unknown_field"
	CredentialsNotAccepted = "credentials_not_accepted"
	InvalidRepositoryName  = "invalid_repository_name"
	InvalidCommitSHA       = "invalid_commit_sha"
	NotFound               = "not_found"
	CacheNotReady          = "cache_not_ready"
	SyncInProgress         = "sync_in_progress"
	PathRejected           = "path_rejected"
	StoragePathUnavailable = "storage_path_unavailable"
	HeadMismatch           = "head_mismatch"
	NotPersisted           = "not_persisted"
	Interrupted            = "interrupted"
	GitTimeout             = "git_timeout"
	PageOutOfRange         = "page_out_of_range"
	NeedsReconciliation    = "needs_reconciliation"
	LeaseHeld              = "lease_held"
)

type Error struct {
	Code   string
	Status int
}

func (e *Error) Error() string { return e.Code }

func (e *Error) StatusCode() int { return e.Status }

func fail(code string, status int) *Error {
	if status == 0 {
		status = http.StatusBadRequest
	}
	return &Error{Code: code, Status: status}
}
