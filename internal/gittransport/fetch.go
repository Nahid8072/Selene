package gittransport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"selene/internal/remoteurl"
)

const (
	discoveryType = "application/x-git-upload-pack-advertisement"
	resultType    = "application/x-git-upload-pack-result"
	requestType   = "application/x-git-upload-pack-request"
)

// DialFunc connects to an already validated ip:port. It must not resolve a name.
type DialFunc func(context.Context, string, string) (net.Conn, error)

// Client speaks Git Smart HTTP version 1. It does not follow redirects itself.
type Client struct {
	Lookup Lookup
	Dial   DialFunc
	Roots  *x509.CertPool
}

// Ref is one advertised branch or tag. Peel is set when the advertisement peeled it.
type Ref struct {
	Name string
	ID   string
	Peel string
}

// Advertisement is a parsed version-1 discovery body.
type Advertisement struct {
	Format       string
	Head         string
	Refs         []Ref
	Empty        bool
	Capabilities map[string]string
}

// Session is one sync's discovery result and its remaining redirect budget.
type Session struct {
	client    *Client
	base      string
	redirects int
	adv       *Advertisement
}

// Advertisement returns the parsed discovery.
func (s *Session) Advertisement() *Advertisement {
	if s == nil {
		return nil
	}
	return s.adv
}

// Base is the repository base after discovery redirects.
func (s *Session) Base() string { return s.base }

// Discover performs the version-1 reference discovery GET.
func (c *Client) Discover(ctx context.Context, stored string) (*Session, error) {
	if c == nil {
		return nil, fail(UpstreamUnavailable)
	}
	checked, err := remoteurl.Check(stored)
	if err != nil {
		return nil, err
	}
	first, err := joinEndpoint(checked.Sanitized, "discovery")
	if err != nil {
		return nil, err
	}
	resp, final, redirects, err := c.exchange(ctx, http.MethodGet, first, nil, 0, discoveryType)
	if err != nil {
		return nil, err
	}
	body, err := readLimited(resp.Body, DiscoveryBodyLimit)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	adv, err := parseAdvertisement(body)
	if err != nil {
		return nil, err
	}
	base, err := endpointBase(final)
	if err != nil {
		return nil, err
	}
	return &Session{client: c, base: base, redirects: redirects, adv: adv}, nil
}

// Upload sends one stateless upload-pack POST and writes pack bytes to dst.
func (s *Session) Upload(ctx context.Context, haves []string, dst io.Writer) error {
	if s == nil || s.client == nil || s.adv == nil {
		return fail(UpstreamUnavailable)
	}
	body, err := buildRequest(s.adv, haves)
	if err != nil {
		return err
	}
	raw, err := joinEndpoint(s.base, "upload")
	if err != nil {
		return err
	}
	resp, _, _, err := s.client.exchange(ctx, http.MethodPost, raw, body, s.redirects, resultType)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return demuxPack(resp.Body, s.adv.sideband(), dst)
}

func (a *Advertisement) sideband() int {
	if a == nil || a.Capabilities == nil {
		return 0
	}
	if _, ok := a.Capabilities["side-band-64k"]; ok {
		return 2
	}
	if _, ok := a.Capabilities["side-band"]; ok {
		return 1
	}
	return 0
}

func (c *Client) exchange(ctx context.Context, method, raw string, body []byte, redirects int, media string) (*http.Response, string, int, error) {
	current := raw
	for {
		resp, err := c.one(ctx, method, current, body)
		if err != nil {
			return nil, "", redirects, err
		}
		if isRedirect(resp.StatusCode) {
			resp.Body.Close()
			redirects++
			if redirects > remoteurl.MaxRedirects {
				return nil, "", redirects, fail(RedirectLimitExceeded)
			}
			next, vErr := nextURL(current, method, resp)
			if vErr != nil {
				return nil, "", redirects, vErr
			}
			if method == http.MethodPost && (resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusSeeOther) {
				return nil, "", redirects, fail(UpstreamUnavailable)
			}
			current = next
			continue
		}
		if err := responseOK(resp, media); err != nil {
			resp.Body.Close()
			return nil, "", redirects, err
		}
		return resp, current, redirects, nil
	}
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	buf, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fail(UpstreamUnavailable)
	}
	if int64(len(buf)) > limit {
		return nil, fail(UpstreamUnavailable)
	}
	return buf, nil
}

func (c *Client) one(ctx context.Context, method, raw string, body []byte) (*http.Response, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fail(InvalidRemoteURL)
	}
	host := u.Hostname()
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		if remoteurl.ProhibitedIP(ip) {
			return nil, fail(RemoteAddressRejected)
		}
		if v4 := ip.To4(); v4 != nil {
			ip = append(net.IP(nil), v4...)
		}
		ips = []net.IP{ip}
	} else {
		ips, err = resolve(ctx, host, c.Lookup)
		if err != nil {
			return nil, err
		}
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	allowed := map[string]struct{}{}
	for _, ip := range ips {
		key, ok := addrKey(ip)
		if !ok {
			return nil, fail(DNSResolutionFailed)
		}
		allowed[key.String()] = struct{}{}
	}
	tlsConf := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: c.Roots}
	transport := &http.Transport{
		Proxy:                 func(*http.Request) (*url.URL, error) { return nil, nil },
		DisableKeepAlives:     true,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
		ResponseHeaderTimeout: FirstByteTimeout,
		DialTLSContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
			_ = network
			_ = addr
			hctx, cancel := context.WithTimeout(dctx, DialTimeout)
			defer cancel()
			var last error
			for _, ip := range ips {
				key, ok := addrKey(ip)
				if !ok {
					return nil, fail(DNSResolutionFailed)
				}
				if _, ok := allowed[key.String()]; !ok {
					return nil, fail(RemoteAddressRejected)
				}
				target := net.JoinHostPort(ip.String(), port)
				conn, dErr := c.dial(hctx, "tcp", target)
				if dErr != nil {
					last = dErr
					continue
				}
				tlsConn := tls.Client(conn, tlsConf)
				if err := tlsConn.HandshakeContext(hctx); err != nil {
					conn.Close()
					last = err
					continue
				}
				return idleConn{Conn: tlsConn, idle: IdleByteTimeout}, nil
			}
			if hctx.Err() != nil || dctx.Err() != nil {
				return nil, fail(GitTimeout)
			}
			if last == nil {
				return nil, fail(UpstreamUnavailable)
			}
			return nil, fail(UpstreamUnavailable)
		},
	}
	defer transport.CloseIdleConnections()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, rdr)
	if err != nil {
		return nil, fail(InvalidRemoteURL)
	}
	req.Header.Set("Git-Protocol", "version=1")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	if method == http.MethodGet {
		req.Header.Set("Accept", discoveryType)
	} else {
		req.Header.Set("Content-Type", requestType)
		req.Header.Set("Accept", resultType)
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fail(GitTimeout)
		}
		return nil, fail(UpstreamUnavailable)
	}
	return resp, nil
}

func (c *Client) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if c.Dial != nil {
		return c.Dial(ctx, network, address)
	}
	var d net.Dialer
	return d.DialContext(ctx, network, address)
}

type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(c.idle))
	return c.Conn.Read(p)
}

func isRedirect(code int) bool {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func nextURL(current, method string, resp *http.Response) (string, error) {
	locs := resp.Header.Values("Location")
	if len(locs) != 1 || locs[0] == "" {
		return "", fail(InvalidRemoteURL)
	}
	base, err := url.Parse(current)
	if err != nil {
		return "", fail(InvalidRemoteURL)
	}
	rel, err := url.Parse(locs[0])
	if err != nil {
		return "", fail(InvalidRemoteURL)
	}
	resolved := base.ResolveReference(rel)
	kind := endpointKind(current)
	return normalizeTarget(resolved, kind)
}

func endpointKind(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "base"
	}
	_, kind := splitPath(u)
	return kind
}

func normalizeTarget(u *url.URL, fallback string) (string, error) {
	if u.User != nil {
		return "", fail(remoteurl.CredentialsNotAccepted)
	}
	baseURL, kind := splitPath(u)
	if kind == "base" {
		kind = fallback
	}
	rawQuery := u.RawQuery
	switch kind {
	case "discovery":
		if rawQuery != "service=git-upload-pack" {
			return "", fail(InvalidRemoteURL)
		}
	case "upload":
		if rawQuery != "" {
			return "", fail(InvalidRemoteURL)
		}
	default:
		if rawQuery != "" {
			return "", fail(InvalidRemoteURL)
		}
	}
	checked, err := remoteurl.Check(baseURL)
	if err != nil {
		return "", err
	}
	if kind != "discovery" && kind != "upload" {
		kind = fallback
	}
	return joinEndpoint(checked.Sanitized, kind)
}

func splitPath(u *url.URL) (string, string) {
	path := strings.TrimSuffix(u.Path, "/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	kind := "base"
	switch {
	case len(parts) >= 2 && parts[len(parts)-2] == "info" && parts[len(parts)-1] == "refs":
		parts = parts[:len(parts)-2]
		kind = "discovery"
	case len(parts) >= 1 && parts[len(parts)-1] == "git-upload-pack":
		parts = parts[:len(parts)-1]
		kind = "upload"
	}
	clone := *u
	clone.RawQuery = ""
	clone.Fragment = ""
	clone.User = nil
	if len(parts) == 0 || (len(parts) == 1 && parts[0] == "") {
		clone.Path = ""
	} else {
		clone.Path = "/" + strings.Join(parts, "/")
	}
	return clone.String(), kind
}

func joinEndpoint(base, kind string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", fail(InvalidRemoteURL)
	}
	path := strings.TrimSuffix(u.Path, "/")
	switch kind {
	case "discovery":
		u.Path = path + "/info/refs"
		u.RawQuery = "service=git-upload-pack"
	case "upload":
		u.Path = path + "/git-upload-pack"
		u.RawQuery = ""
	default:
		return "", fail(InvalidRemoteURL)
	}
	u.Fragment = ""
	return u.String(), nil
}

func endpointBase(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fail(InvalidRemoteURL)
	}
	base, _ := splitPath(u)
	checked, err := remoteurl.Check(base)
	if err != nil {
		return "", err
	}
	return checked.Sanitized, nil
}

func responseOK(resp *http.Response, media string) error {
	if err := headersOK(resp.Header); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fail(UpstreamUnavailable)
	}
	cts := resp.Header.Values("Content-Type")
	if len(cts) != 1 {
		return fail(UpstreamUnavailable)
	}
	mt, params, err := mime.ParseMediaType(cts[0])
	if err != nil || mt != media || len(params) != 0 {
		return fail(UpstreamUnavailable)
	}
	enc := resp.Header.Values("Content-Encoding")
	if len(enc) > 0 && !(len(enc) == 1 && strings.EqualFold(strings.TrimSpace(enc[0]), "identity")) {
		return fail(UpstreamUnavailable)
	}
	return nil
}

func headersOK(h http.Header) error {
	fields := 0
	total := 0
	for k, vs := range h {
		fields += len(vs)
		if fields > MaxHeaderFields {
			return fail(UpstreamUnavailable)
		}
		for _, v := range vs {
			if len(v) > MaxHeaderValue {
				return fail(UpstreamUnavailable)
			}
			total += len(k) + len(v) + 4
			if total > HeaderBlockLimit {
				return fail(UpstreamUnavailable)
			}
		}
	}
	return nil
}

func parseAdvertisement(body []byte) (*Advertisement, error) {
	r := bufio.NewReader(bytes.NewReader(body))
	line, err := readPkt(r)
	if err != nil || line.flush || trimLF(line.payload) != "# service=git-upload-pack" {
		return nil, fail(UpstreamUnavailable)
	}
	flush, err := readPkt(r)
	if err != nil || !flush.flush {
		return nil, fail(UpstreamUnavailable)
	}
	ver, err := readPkt(r)
	if err != nil || ver.flush || trimLF(ver.payload) != "version 1" {
		return nil, fail(UpstreamUnavailable)
	}
	var lines []pkt
	for {
		p, err := readPkt(r)
		if err != nil {
			return nil, err
		}
		if p.flush {
			rest, err := io.ReadAll(r)
			if err != nil || len(bytes.TrimSpace(rest)) != 0 {
				return nil, fail(UpstreamUnavailable)
			}
			break
		}
		lines = append(lines, p)
		if len(lines) > MaxAdvertisedRefs+2 {
			return nil, fail(UpstreamUnavailable)
		}
	}
	return parseRefs(lines)
}

func parseRefs(lines []pkt) (*Advertisement, error) {
	if len(lines) == 0 {
		return nil, fail(UpstreamUnavailable)
	}
	adv := &Advertisement{Format: "sha1", Capabilities: map[string]string{}}
	type item struct {
		name string
		id   string
		peel bool
	}
	var items []item
	for i, line := range lines {
		text := trimLF(line.payload)
		left, caps, hasCaps := strings.Cut(text, "\x00")
		if hasCaps && i != 0 {
			return nil, fail(UpstreamUnavailable)
		}
		oid, name, ok := strings.Cut(left, " ")
		if !ok || name == "" || strings.Contains(name, " ") {
			return nil, fail(UpstreamUnavailable)
		}
		if i == 0 {
			adv.Capabilities = parseCaps(caps)
			if v, ok := adv.Capabilities["object-format"]; ok {
				if v != "sha1" && v != "sha256" {
					return nil, fail(UpstreamUnavailable)
				}
				adv.Format = v
			}
		}
		items = append(items, item{name: name, id: oid})
	}
	if len(items) == 1 && items[0].name == "capabilities^{}" {
		width := 40
		if adv.Format == "sha256" {
			width = 64
		}
		if items[0].id != strings.Repeat("0", width) {
			return nil, fail(UpstreamUnavailable)
		}
		adv.Empty = true
		return adv, nil
	}
	names := make([]string, 0, len(items))
	seen := map[string]struct{}{}
	heads := 0
	for _, it := range items {
		if strings.HasSuffix(it.name, "^{}") {
			base := strings.TrimSuffix(it.name, "^{}")
			if base == "HEAD" || !ValidRef(base) || !validOID(it.id, adv.Format) {
				return nil, fail(UpstreamUnavailable)
			}
			if _, ok := seen[base]; !ok {
				return nil, fail(UpstreamUnavailable)
			}
			continue
		}
		if it.name == "HEAD" {
			heads++
			if heads > 1 || !validOID(it.id, adv.Format) || strings.Trim(it.id, "0") == "" {
				return nil, fail(UpstreamUnavailable)
			}
			adv.Head = it.id
			continue
		}
		if !ValidRef(it.name) || !validOID(it.id, adv.Format) {
			return nil, fail(UpstreamUnavailable)
		}
		if _, ok := seen[it.name]; ok {
			return nil, fail(UpstreamUnavailable)
		}
		seen[it.name] = struct{}{}
		names = append(names, it.name)
	}
	if namespaceConflict(names) {
		return nil, fail(UpstreamUnavailable)
	}
	peels := map[string]string{}
	for _, it := range items {
		if strings.HasSuffix(it.name, "^{}") {
			base := strings.TrimSuffix(it.name, "^{}")
			if _, ok := peels[base]; ok {
				return nil, fail(UpstreamUnavailable)
			}
			peels[base] = it.id
		}
	}
	for _, it := range items {
		if it.name == "HEAD" || strings.HasSuffix(it.name, "^{}") {
			continue
		}
		if !strings.HasPrefix(it.name, "refs/heads/") && !strings.HasPrefix(it.name, "refs/tags/") {
			continue
		}
		adv.Refs = append(adv.Refs, Ref{Name: it.name, ID: it.id, Peel: peels[it.name]})
	}
	if len(names) > MaxAdvertisedRefs {
		return nil, fail(UpstreamUnavailable)
	}
	return adv, nil
}

func parseCaps(s string) map[string]string {
	out := map[string]string{}
	for _, tok := range strings.Fields(s) {
		k, v, _ := strings.Cut(tok, "=")
		if _, ok := out[k]; ok {
			continue
		}
		out[k] = v
	}
	return out
}

func buildRequest(adv *Advertisement, haves []string) ([]byte, error) {
	var caps []string
	if _, ok := adv.Capabilities["side-band-64k"]; ok {
		caps = append(caps, "side-band-64k", "no-progress")
	} else if _, ok := adv.Capabilities["side-band"]; ok {
		caps = append(caps, "side-band", "no-progress")
	}
	if _, ok := adv.Capabilities["thin-pack"]; ok {
		caps = append(caps, "thin-pack")
	}
	if _, ok := adv.Capabilities["ofs-delta"]; ok {
		caps = append(caps, "ofs-delta")
	}
	if _, ok := adv.Capabilities["object-format"]; ok {
		caps = append(caps, "object-format="+adv.Format)
	}
	if _, ok := adv.Capabilities["agent"]; ok {
		caps = append(caps, "agent=selene")
	}
	if len(adv.Refs) == 0 {
		return nil, fail(UpstreamUnavailable)
	}
	var buf bytes.Buffer
	for i, ref := range adv.Refs {
		line := "want " + ref.ID
		if i == 0 && len(caps) > 0 {
			line += " " + strings.Join(caps, " ")
		}
		if err := writePkt(&buf, line+"\n"); err != nil {
			return nil, err
		}
	}
	if buf.Len() > RequestBodyLimit {
		return nil, fail(UpstreamUnavailable)
	}
	buf.WriteString("0000")
	if len(haves) > MaxHaves {
		haves = haves[:MaxHaves]
	}
	for _, have := range haves {
		if !validOID(have, adv.Format) {
			return nil, fail(UpstreamUnavailable)
		}
		var one bytes.Buffer
		if err := writePkt(&one, "have "+have+"\n"); err != nil {
			return nil, err
		}
		if buf.Len()+one.Len()+9 > RequestBodyLimit {
			break
		}
		buf.Write(one.Bytes())
	}
	if err := writePkt(&buf, "done\n"); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// UploadPinned fetches only the advertised object id sha, not every ref.
func (s *Session) UploadPinned(ctx context.Context, sha string, dst io.Writer) error {
	if s == nil || s.client == nil || s.adv == nil {
		return fail(UpstreamUnavailable)
	}
	body, err := buildPinnedRequest(s.adv, sha, nil)
	if err != nil {
		return err
	}
	raw, err := joinEndpoint(s.base, "upload")
	if err != nil {
		return err
	}
	resp, _, _, err := s.client.exchange(ctx, http.MethodPost, raw, body, s.redirects, resultType)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return demuxPack(resp.Body, s.adv.sideband(), dst)
}

func buildPinnedRequest(adv *Advertisement, sha string, haves []string) ([]byte, error) {
	if adv == nil || !advertises(adv, sha) {
		return nil, fail(UpstreamUnavailable)
	}
	var caps []string
	if _, ok := adv.Capabilities["side-band-64k"]; ok {
		caps = append(caps, "side-band-64k", "no-progress")
	} else if _, ok := adv.Capabilities["side-band"]; ok {
		caps = append(caps, "side-band", "no-progress")
	}
	if _, ok := adv.Capabilities["thin-pack"]; ok {
		caps = append(caps, "thin-pack")
	}
	if _, ok := adv.Capabilities["ofs-delta"]; ok {
		caps = append(caps, "ofs-delta")
	}
	if _, ok := adv.Capabilities["object-format"]; ok {
		caps = append(caps, "object-format="+adv.Format)
	}
	if _, ok := adv.Capabilities["agent"]; ok {
		caps = append(caps, "agent=selene")
	}
	var buf bytes.Buffer
	line := "want " + strings.ToLower(sha)
	if len(caps) > 0 {
		line += " " + strings.Join(caps, " ")
	}
	if err := writePkt(&buf, line+"\n"); err != nil {
		return nil, err
	}
	buf.WriteString("0000")
	if err := writePkt(&buf, "done\n"); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func advertises(adv *Advertisement, sha string) bool {
	if adv == nil || !validOID(sha, adv.Format) {
		return false
	}
	if strings.EqualFold(adv.Head, sha) {
		return true
	}
	for _, ref := range adv.Refs {
		if strings.EqualFold(ref.ID, sha) || strings.EqualFold(ref.Peel, sha) {
			return true
		}
	}
	return false
}

func demuxPack(r io.Reader, sideband int, dst io.Writer) error {
	limited := &io.LimitedReader{R: r, N: ResponseBodyLimit + 1}
	if sideband == 0 {
		buf, err := readLimited(limited, ResponseBodyLimit)
		if err != nil {
			return err
		}
		i := bytes.Index(buf, []byte("PACK"))
		if i < 0 {
			return fail(UpstreamUnavailable)
		}
		if _, err := dst.Write(buf[i:]); err != nil {
			return fail(UpstreamUnavailable)
		}
		return nil
	}
	var wrote int64
	for {
		p, err := readPkt(limited)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if p.flush {
			continue
		}
		text := trimLF(p.payload)
		if strings.HasPrefix(text, "ACK") || text == "NAK" {
			continue
		}
		if strings.HasPrefix(text, "ERR") || len(p.payload) == 0 {
			return fail(UpstreamUnavailable)
		}
		switch p.payload[0] {
		case 1:
			n, werr := dst.Write(p.payload[1:])
			wrote += int64(n)
			if werr != nil || wrote > ResponseBodyLimit {
				return fail(UpstreamUnavailable)
			}
		case 2:
		case 3:
			return fail(UpstreamUnavailable)
		default:
			return fail(UpstreamUnavailable)
		}
	}
	if limited.N == 0 || wrote == 0 {
		return fail(UpstreamUnavailable)
	}
	return nil
}
