package registry

import "net/http"

const (
	InvalidRequestBody     = "invalid_request_body"
	UnknownField           = "unknown_field"
	CredentialsNotAccepted = "credentials_not_accepted"
	InvalidCommitSHA       = "invalid_commit_sha"
	NotFound               = "not_found"
	NotPersisted           = "not_persisted"
	PageOutOfRange         = "page_out_of_range"
	ResourceAlreadyExists  = "resource_already_exists"
)

type Error struct {
	Code   string
	Status int
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func (e *Error) StatusCode() int { return e.Status }

func fail(code string, status int) *Error {
	if status == 0 {
		status = http.StatusBadRequest
	}
	return &Error{Code: code, Status: status}
}
