package register

import (
	"context"
	"errors"
	"net"
	"time"

	"selene/internal/remoteurl"
)

const dnsBudget = 5 * time.Second

// Lookup resolves one hostname. Tests inject it. Production passes DefaultLookup.
type Lookup func(context.Context, string) ([]net.IP, error)

// DefaultLookup is the process resolver. Registration calls it at most once per request.
func DefaultLookup(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		out = append(out, addr.IP)
	}
	return out, nil
}

func resolveHost(parent context.Context, host string, lookup Lookup) *Error {
	if lookup == nil {
		return failCode(DNSResolutionFailed)
	}
	ctx, cancel := context.WithTimeout(parent, dnsBudget)
	defer cancel()
	addrs, err := lookup(ctx, host)
	if ctx.Err() != nil {
		return failCode(DNSResolutionFailed)
	}
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound && !dnsErr.IsTimeout && !dnsErr.IsTemporary {
			return failCode(RemoteUnresolvable)
		}
		return failCode(DNSResolutionFailed)
	}
	if len(addrs) == 0 {
		return failCode(RemoteUnresolvable)
	}
	for _, ip := range addrs {
		if ip == nil || remoteurl.ProhibitedIP(ip) {
			if ip == nil {
				return failCode(DNSResolutionFailed)
			}
			return failCode(remoteurl.RemoteAddressRejected)
		}
	}
	return nil
}
