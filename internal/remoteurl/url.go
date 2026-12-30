// Package remoteurl validates repository URLs under D25–D28 and D32's
// surrounding URL rules. It does not resolve DNS, follow HTTP redirects,
// or open a connection. A hostname that passes here is not fetch permission.
package remoteurl

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

const (
	InvalidRemoteURL       = "invalid_remote_url"
	CredentialsNotAccepted = "credentials_not_accepted"
	UnsupportedScheme      = "unsupported_scheme"
	RemoteAddressRejected  = "remote_address_rejected"
	RedirectLimitExceeded  = "redirect_limit_exceeded"
)

// MaxRedirects is the number of redirect destinations that may be revalidated.
// A further destination is redirect_limit_exceeded and is not inspected.
const MaxRedirects = 5

// options holds the D27 exceptions. The zero value is the production policy:
// HTTPS only, empty allow-list, no fixture root. Check and Follow always pass
// the zero value. Only tests in this package set the fields. Nothing reads
// the environment.
type options struct {
	fixtureRoot         string
	allowTestHTTPOrigin bool
}

// Result is the sanitized URL. HostIsIP reports that the host was an IP
// literal classified here. A false HostIsIP means the host is a name and
// this package did not resolve it.
type Result struct {
	Sanitized string
	HostIsIP  bool
}

// Error is a stable code. The text is only that code.
type Error struct {
	Code string
}

func (e *Error) Error() string { return e.Code }

func code(c string) error { return &Error{Code: c} }

// Check applies the production policy.
func Check(raw string) (Result, error) {
	return validate(raw, options{})
}

// Follow revalidates initial and each supplied redirect destination under the
// production policy. It does not open a connection. More than five destinations
// returns redirect_limit_exceeded without inspecting the sixth or later.
func Follow(initial string, hops []string) (Result, error) {
	return follow(initial, hops, options{})
}

// validate applies the D25 first-match order:
// parse, userinfo, scheme, empty HTTPS host, port, prohibited IP, query.
func validate(raw string, opt options) (Result, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Opaque != "" && u.Host == "" && !strings.EqualFold(u.Scheme, "file") {
		return Result{}, code(InvalidRemoteURL)
	}
	if u.User != nil {
		return Result{}, code(CredentialsNotAccepted)
	}

	scheme := strings.ToLower(u.Scheme)
	testHTTP := isTestHTTPOrigin(u, opt)
	var fileCanonical string
	fileOK := false
	if scheme == "file" {
		fileCanonical, fileOK = fileInside(u, opt.fixtureRoot)
	}
	if scheme != "https" && !testHTTP && !fileOK {
		return Result{}, code(UnsupportedScheme)
	}
	if scheme == "https" && u.Hostname() == "" {
		return Result{}, code(InvalidRemoteURL)
	}
	port := u.Port()
	if port != "" {
		n, convErr := strconv.Atoi(port)
		if convErr != nil || n < 1 || n > 65535 {
			return Result{}, code(InvalidRemoteURL)
		}
	}
	ip, zoned, literal := ipLiteral(u.Hostname())
	if literal && prohibited(ip) && !testHTTP {
		return Result{}, code(RemoteAddressRejected)
	}
	if hasQuery(raw, u) {
		return Result{}, code(InvalidRemoteURL)
	}
	if literal && zoned {
		return Result{}, code(InvalidRemoteURL)
	}

	if fileOK {
		return Result{Sanitized: "file://" + strings.ReplaceAll(fileCanonical, "\\", "/")}, nil
	}
	host, isIP := canonicalHost(u.Hostname())
	return Result{
		Sanitized: formatURL(scheme, host, isIP, port, u.EscapedPath()),
		HostIsIP:  isIP,
	}, nil
}

func follow(initial string, hops []string, opt options) (Result, error) {
	cur, err := validate(initial, opt)
	if err != nil {
		return Result{}, err
	}
	for i, hop := range hops {
		if i >= MaxRedirects {
			return Result{}, code(RedirectLimitExceeded)
		}
		cur, err = validate(hop, opt)
		if err != nil {
			return Result{}, err
		}
	}
	return cur, nil
}

func isTestHTTPOrigin(u *url.URL, opt options) bool {
	if !opt.allowTestHTTPOrigin || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	return u.Hostname() == "127.0.0.1" && u.Port() == "18080"
}

// ipLiteral reports an IP literal, including an IPv6 zone form that
// net.ParseIP rejects. A zone-scoped literal is not a DNS hostname.
func ipLiteral(host string) (net.IP, bool, bool) {
	if ip := net.ParseIP(host); ip != nil {
		return ip, false, true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		ip := net.ParseIP(addr.WithZone("").String())
		if ip == nil {
			return nil, addr.Zone() != "", false
		}
		return ip, addr.Zone() != "", true
	}
	if i := strings.IndexByte(host, '%'); i > 0 {
		if ip := net.ParseIP(host[:i]); ip != nil {
			return ip, true, true
		}
	}
	return nil, false, false
}

func hasQuery(raw string, u *url.URL) bool {
	if u.RawQuery != "" || u.ForceQuery {
		return true
	}
	q := strings.IndexByte(raw, '?')
	if q < 0 {
		return false
	}
	hash := strings.IndexByte(raw, '#')
	return hash < 0 || q < hash
}

func canonicalHost(host string) (string, bool) {
	ip := net.ParseIP(host)
	if ip == nil {
		return strings.ToLower(host), false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String(), true
	}
	return ip.String(), true
}

func formatURL(scheme, host string, isIP bool, port, path string) string {
	var b strings.Builder
	b.WriteString(scheme)
	b.WriteString("://")
	if isIP && strings.Contains(host, ":") {
		b.WriteByte('[')
		b.WriteString(host)
		b.WriteByte(']')
	} else {
		b.WriteString(host)
	}
	if port != "" && !defaultPort(scheme, port) {
		b.WriteByte(':')
		b.WriteString(port)
	}
	b.WriteString(path)
	return b.String()
}

func defaultPort(scheme, port string) bool {
	return (scheme == "https" && port == "443") || (scheme == "http" && port == "80")
}

// ProhibitedIP reports a D25 prohibited address after IPv4-mapped normalization.
// It does not resolve a name.
func ProhibitedIP(ip net.IP) bool {
	return prohibited(ip)
}

func prohibited(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip.Equal(net.ParseIP("169.254.169.254")) || ip.Equal(net.ParseIP("fd00:ec2::254")) {
		return true
	}
	return false
}
