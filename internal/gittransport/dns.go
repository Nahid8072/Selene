package gittransport

import (
	"context"
	"errors"
	"net"
	"net/netip"

	"selene/internal/remoteurl"
)

// Lookup resolves one hostname. Tests inject it. Production uses the process resolver.
type Lookup func(context.Context, string) ([]net.IP, error)

// DefaultLookup is one uncached resolver call.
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

func resolve(parent context.Context, host string, lookup Lookup) ([]net.IP, error) {
	if lookup == nil {
		return nil, fail(DNSResolutionFailed)
	}
	ctx, cancel := context.WithTimeout(parent, DNSBudget)
	defer cancel()
	addrs, err := lookup(ctx, host)
	if ctx.Err() != nil {
		return nil, fail(DNSResolutionFailed)
	}
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound && !dnsErr.IsTimeout && !dnsErr.IsTemporary {
			return nil, fail(RemoteUnresolvable)
		}
		return nil, fail(DNSResolutionFailed)
	}
	if len(addrs) == 0 {
		return nil, fail(RemoteUnresolvable)
	}
	out := make([]net.IP, 0, len(addrs))
	for _, ip := range addrs {
		if ip == nil {
			return nil, fail(DNSResolutionFailed)
		}
		if v4 := ip.To4(); v4 != nil {
			ip = append(net.IP(nil), v4...)
		}
		if remoteurl.ProhibitedIP(ip) {
			return nil, fail(RemoteAddressRejected)
		}
		out = append(out, ip)
	}
	return out, nil
}

func addrKey(ip net.IP) (netip.Addr, bool) {
	if ip == nil {
		return netip.Addr{}, false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}
