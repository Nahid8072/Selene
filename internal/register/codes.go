package register

import "net/http"

const (
	InvalidRequestBody          = "invalid_request_body"
	CredentialsNotAccepted      = "credentials_not_accepted"
	UnknownField                = "unknown_field"
	InvalidProvider             = "invalid_provider"
	InvalidRepositoryName       = "invalid_repository_name"
	InvalidDefaultBranch        = "invalid_default_branch"
	RepositoryAlreadyRegistered = "repository_already_registered"
	StoragePathUnavailable      = "storage_path_unavailable"
	PathRejected                = "path_rejected"
	RemoteUnresolvable          = "remote_unresolvable"
	DNSResolutionFailed         = "dns_resolution_failed"
	NotPersisted                = "not_persisted"
	NotFound                    = "not_found"
	PageOutOfRange              = "page_out_of_range"
)

// Error is one D44 failure. The text is only the stable code.
type Error struct {
	Status int
	Code   string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func fail(status int, code string) *Error {
	return &Error{Status: status, Code: code}
}

func failCode(code string) *Error {
	switch code {
	case RepositoryAlreadyRegistered:
		return fail(http.StatusConflict, code)
	case NotFound:
		return fail(http.StatusNotFound, code)
	case StoragePathUnavailable, NotPersisted:
		return fail(http.StatusInternalServerError, code)
	case DNSResolutionFailed:
		return fail(http.StatusServiceUnavailable, code)
	default:
		return fail(http.StatusBadRequest, code)
	}
}
