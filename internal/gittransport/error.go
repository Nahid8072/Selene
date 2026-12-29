package gittransport

import "selene/internal/remoteurl"

const (
	UpstreamUnavailable    = "upstream_unavailable"
	GitTimeout             = "git_timeout"
	RedirectLimitExceeded  = remoteurl.RedirectLimitExceeded
	InvalidRemoteURL       = remoteurl.InvalidRemoteURL
	UnsupportedScheme      = remoteurl.UnsupportedScheme
	RemoteAddressRejected  = remoteurl.RemoteAddressRejected
	RemoteUnresolvable     = "remote_unresolvable"
	DNSResolutionFailed    = "dns_resolution_failed"
	CredentialsNotAccepted = remoteurl.CredentialsNotAccepted
)

// Error is a stable operation code. The text is only that code.
type Error struct {
	Code string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func fail(code string) error { return &Error{Code: code} }

func CodeOf(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := err.(*Error); ok {
		return e.Code
	}
	if e, ok := err.(*remoteurl.Error); ok {
		return e.Code
	}
	return UpstreamUnavailable
}
