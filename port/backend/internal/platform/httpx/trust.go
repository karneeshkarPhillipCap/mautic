package httpx

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"

	"mauticgo/internal/platform/config"
)

// This file copies the parts of Symfony Request
// (vendor/symfony/http-foundation/Request.php) that TrustMiddleware
// (app/middlewares/TrustMiddleware.php) turns on: trusted proxies, trusted
// headers and trusted hosts.

// Trusted header types, Request::HEADER_* (Request.php lines 45-50).
type trustedHeader int

const (
	hdrForwarded trustedHeader = iota
	hdrFor
	hdrHost
	hdrProto
	hdrPort
)

// trustedHeaderNames is Request::TRUSTED_HEADERS (Request.php lines 83-90).
// TrustMiddleware passes Request::getTrustedHeaderSet(), which is still the
// default -1 (all bits) when it runs, so all of these headers are trusted.
var trustedHeaderNames = [...]string{
	hdrForwarded: "Forwarded",
	hdrFor:       "X-Forwarded-For",
	hdrHost:      "X-Forwarded-Host",
	hdrProto:     "X-Forwarded-Proto",
	hdrPort:      "X-Forwarded-Port",
}

// forwardedParams is Request::FORWARDED_PARAMS (Request.php lines 67-72).
var forwardedParams = [...]string{
	hdrFor:   "for",
	hdrHost:  "host",
	hdrProto: "proto",
	hdrPort:  "host",
}

// The two Symfony exceptions that the request checks can throw. Symfony
// turns both into a 400 response (RequestExceptionInterface).
var (
	errSuspicious  = errors.New("suspicious operation")
	errConflicting = errors.New("conflicting forwarded headers")
)

// trust is the trust state of one request.
type trust struct {
	remoteAddr   string
	proxies      []string        // Request::$trustedProxies
	hostLiterals map[string]bool // Request::$trustedHostsLiterals
	hostRegexps  []*regexp.Regexp
	hostsSet     bool // trusted_hosts is set, even if no pattern compiled

	// Cache of host(): Symfony caches the result in the Request too.
	hostDone bool
	hostVal  string
	hostErr  error
}

func remoteIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// trustOf gives the trust state of r. Outside the middleware stack it is
// the Symfony default: no trusted proxies and no trusted hosts.
func trustOf(r *http.Request) *trust {
	if s := stateOf(r); s != nil && s.trust != nil {
		return s.trust
	}
	return &trust{remoteAddr: remoteIP(r)}
}

// newTrust copies TrustMiddleware::handle (TrustMiddleware.php lines 26-39).
// An error means PHP would throw a TypeError for that config.
func newTrust(r *http.Request) (*trust, error) {
	t := &trust{remoteAddr: remoteIP(r)}

	if v, ok := fileValue(r, "trusted_proxies"); ok && config.Truthy(v) {
		list, err := phpStringList("trusted_proxies", v)
		if err != nil {
			return nil, err
		}
		t.proxies = setTrustedProxies(list, t.remoteAddr)
	}

	if v, ok := fileValue(r, "trusted_hosts"); ok && config.Truthy(v) {
		list, err := phpStringList("trusted_hosts", v)
		if err != nil {
			return nil, err
		}
		t.setTrustedHosts(r, list)
	}
	return t, nil
}

// phpStringList gives the values of a PHP array config value as strings.
func phpStringList(key string, v config.Value) ([]string, error) {
	a, ok := v.(*config.Array)
	if !ok {
		return nil, fmt.Errorf("httpx: config %q must be an array, got %s", key, config.TypeName(v))
	}
	var out []string
	var err error
	a.Each(func(_ config.Key, item config.Value) {
		if err != nil {
			return
		}
		s, e := config.ToPHPString(item)
		if e != nil {
			err = fmt.Errorf("httpx: config %q: %w", key, e)
			return
		}
		out = append(out, s)
	})
	return out, err
}

// setTrustedProxies is Request::setTrustedProxies (Request.php lines 647-665).
func setTrustedProxies(proxies []string, remoteAddr string) []string {
	out := append([]string(nil), proxies...)
	for i, p := range out {
		if p == "REMOTE_ADDR" {
			out[i] = remoteAddr // REMOTE_ADDR is always set under a web server
			break
		}
	}
	idx := -1
	for i, p := range out {
		if p == "PRIVATE_SUBNETS" {
			idx = i
			break
		}
	}
	if idx < 0 {
		for i, p := range out {
			if p == "private_ranges" {
				idx = i
				break
			}
		}
	}
	if idx >= 0 {
		out = append(out[:idx:idx], out[idx+1:]...)
		out = append(out, privateSubnets()...)
	}
	return out
}

// setTrustedHosts is Request::setTrustedHosts (Request.php lines 694-710):
// "^literal$" patterns go to a lookup table, the rest are case-insensitive
// regular expressions ({pattern}i). Symfony joins the regexps in one branch
// reset group; testing them one by one gives the same result.
func (t *trust) setTrustedHosts(r *http.Request, patterns []string) {
	t.hostLiterals = map[string]bool{}
	t.hostsSet = len(patterns) > 0
	for _, p := range patterns {
		if lit, ok := hostLiteral(p); ok {
			t.hostLiterals[lit] = true
			continue
		}
		re, err := regexp.Compile("(?i)" + p)
		if err != nil {
			// PCRE has features (lookaround, backrefs, possessive) that Go
			// regexp does not have. Such a pattern never matches here, which
			// fails closed. A pattern that is invalid in PCRE too never
			// matches in PHP either.
			Logger(r).Warn("trusted_hosts pattern cannot be used in Go", "pattern", p, "error", err)
			continue
		}
		t.hostRegexps = append(t.hostRegexps, re)
	}
}

// hostLiteral copies the match of '{^\^((?:[a-z0-9_:-]|\\[^a-z0-9])++)\$$}Di'
// and the unescape that follows it (Request.php lines 701-703).
func hostLiteral(p string) (string, bool) {
	if len(p) < 3 || p[0] != '^' || p[len(p)-1] != '$' {
		return "", false
	}
	body := p[1 : len(p)-1]
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		c := lowerASCII(body[i])
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == ':', c == '-':
			b.WriteByte(c)
		case c == '\\' && i+1 < len(body):
			n := lowerASCII(body[i+1])
			if n >= 'a' && n <= 'z' || n >= '0' && n <= '9' {
				return "", false
			}
			b.WriteByte(n)
			i++
		default:
			return "", false
		}
	}
	return b.String(), true
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func lowerASCIIString(s string) string {
	b := []byte(s)
	for i, c := range b {
		b[i] = lowerASCII(c)
	}
	return string(b)
}

// fromTrustedProxy is Request::isFromTrustedProxy (Request.php lines 2140-2143).
func (t *trust) fromTrustedProxy() bool {
	return len(t.proxies) > 0 && checkIP(t.remoteAddr, t.proxies)
}

// trustedValues is Request::getTrustedValues (Request.php lines 2150-2205).
// When ip is set, the values are client IPs and get filtered. conflict is
// true where Symfony throws ConflictingHeadersException; the values are then
// what Symfony gives on the next call.
func (t *trust) trustedValues(r *http.Request, typ trustedHeader, ip *string) (vals []string, conflict bool) {
	var clientValues, forwardedValues []string

	if h, ok := phpHeader(r, trustedHeaderNames[typ]); ok {
		for _, v := range strings.Split(h, ",") {
			if typ == hdrPort {
				clientValues = append(clientValues, "0.0.0.0:"+phpTrim(v))
			} else {
				clientValues = append(clientValues, phpTrim(v))
			}
		}
	}

	if h, ok := phpHeader(r, trustedHeaderNames[hdrForwarded]); ok {
		param := forwardedParams[typ]
		for _, elem := range splitForwarded(h) {
			v, ok := elem[param]
			if !ok {
				continue
			}
			if typ == hdrPort {
				if strings.HasSuffix(v, "]") || !strings.Contains(v, ":") {
					if t.isSecure(r) {
						v = ":443"
					} else {
						v = ":80"
					}
				} else {
					v = v[strings.LastIndexByte(v, ':'):]
				}
				v = "0.0.0.0" + v
			}
			forwardedValues = append(forwardedValues, v)
		}
	}

	if ip != nil {
		clientValues = t.normalizeAndFilterClientIPs(clientValues, *ip)
		forwardedValues = t.normalizeAndFilterClientIPs(forwardedValues, *ip)
	}

	if equalStrings(forwardedValues, clientValues) || len(clientValues) == 0 {
		return forwardedValues, false
	}
	if len(forwardedValues) == 0 {
		return clientValues, false
	}
	if ip != nil {
		return []string{"0.0.0.0", *ip}, true
	}
	return nil, true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// normalizeAndFilterClientIPs is Request::normalizeAndFilterClientIps
// (Request.php lines 2207-2244).
func (t *trust) normalizeAndFilterClientIPs(clientIPs []string, ip string) []string {
	if len(clientIPs) == 0 {
		return nil
	}
	chain := append(append([]string(nil), clientIPs...), ip)
	var kept []string
	firstTrusted := ""
	for _, c := range chain {
		if strings.IndexByte(c, '.') > 0 {
			// Strip :port from IPv4 addresses.
			if i := strings.IndexByte(c, ':'); i > 0 {
				c = c[:i]
			}
		} else if strings.HasPrefix(c, "[") {
			// Strip brackets and :port from IPv6 addresses.
			if i := strings.IndexByte(c[1:], ']'); i >= 0 {
				c = c[1 : i+1]
			} else if len(c) >= 2 {
				c = c[1 : len(c)-1] // substr($ip, 1, false - 1)
			} else {
				c = ""
			}
		}
		if _, ok := parseIP(c); !ok {
			continue
		}
		if checkIP(c, t.proxies) {
			if firstTrusted == "" {
				firstTrusted = c
			}
			continue
		}
		kept = append(kept, c)
	}
	if len(kept) == 0 {
		return []string{firstTrusted}
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept
}

// clientIP is Request::getClientIp() with getClientIps (Request.php lines 861-869).
func (t *trust) clientIP(r *http.Request) string {
	ip := t.remoteAddr
	if !t.fromTrustedProxy() {
		return ip
	}
	vals, _ := t.trustedValues(r, hdrFor, &ip)
	if len(vals) == 0 {
		return ip
	}
	return vals[0]
}

// isSecure is Request::isSecure (Request.php lines 1174-1183). The HTTPS
// server variable is true when the Go server got the request over TLS.
func (t *trust) isSecure(r *http.Request) bool {
	if t.fromTrustedProxy() {
		if proto, _ := t.trustedValues(r, hdrProto, nil); len(proto) > 0 {
			switch lowerASCIIString(proto[0]) {
			case "https", "on", "ssl", "1":
				return true
			}
			return false
		}
	}
	return r.TLS != nil
}

// host is Request::getHost (Request.php lines 1195-1240). An error is where
// Symfony throws; the host is then "", as Symfony gives on the next call.
func (t *trust) host(r *http.Request) (string, error) {
	if !t.hostDone {
		t.hostDone = true
		t.hostVal, t.hostErr = t.computeHost(r)
	}
	return t.hostVal, t.hostErr
}

func (t *trust) computeHost(r *http.Request) (string, error) {
	host := ""
	found := false
	if t.fromTrustedProxy() {
		vals, conflict := t.trustedValues(r, hdrHost, nil)
		if conflict {
			return "", errConflicting
		}
		if len(vals) > 0 {
			host, found = vals[0], true
		}
	}
	if !found {
		host = r.Host
		if host == "" {
			host = localAddr(r) // SERVER_NAME / SERVER_ADDR
		}
	}

	host = lowerASCIIString(stripPort(phpTrim(host)))

	if host != "" && !hostValid(host) {
		return "", fmt.Errorf("%w: invalid host %q", errSuspicious, host)
	}

	if t.hostsSet {
		if t.hostLiterals[host] {
			return host, nil
		}
		for _, re := range t.hostRegexps {
			if re.MatchString(host) {
				return host, nil
			}
		}
		return "", fmt.Errorf("%w: untrusted host %q", errSuspicious, host)
	}
	return host, nil
}

func localAddr(r *http.Request) string {
	if a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		if h, _, err := net.SplitHostPort(a.String()); err == nil {
			return h
		}
	}
	return ""
}

// stripPort is preg_replace('/:\d+$/', ”, $host).
func stripPort(h string) string {
	i := len(h)
	for i > 0 && h[i-1] >= '0' && h[i-1] <= '9' {
		i--
	}
	if i < len(h) && i > 0 && h[i-1] == ':' {
		return h[:i-1]
	}
	return h
}

// phpTrim is PHP trim() with its default characters.
func phpTrim(s string) string { return strings.Trim(s, " \t\n\r\x00\x0b") }

// hostValid is Request::isHostValid (Request.php lines 2266-2278).
func hostValid(host string) bool {
	if host[0] == '[' {
		if host[len(host)-1] != ']' || len(host) < 2 {
			return false
		}
		_, ok := validIPv6(host[1 : len(host)-1])
		return ok
	}
	if endsWithDotNumber(host) {
		_, ok := validIPv4(host)
		return ok
	}
	// '' === preg_replace('/[-a-zA-Z0-9_]++\.?/', '', $host)
	i := 0
	for i < len(host) {
		start := i
		for i < len(host) && isLabelByte(host[i]) {
			i++
		}
		if i == start {
			return false
		}
		if i < len(host) && host[i] == '.' {
			i++
		}
	}
	return true
}

func isLabelByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

// endsWithDotNumber is preg_match('/\.[0-9]++\.?$/D', $host).
func endsWithDotNumber(h string) bool {
	h = strings.TrimSuffix(h, ".")
	i := len(h)
	for i > 0 && h[i-1] >= '0' && h[i-1] <= '9' {
		i--
	}
	return i < len(h) && i > 0 && h[i-1] == '.'
}

// checkRouting copies the Symfony calls made on every main request, in
// order. ValidateRequestListener (priority 256,
// vendor/symfony/http-kernel/EventListener/ValidateRequestListener.php)
// calls getClientIps() and getHost(). RouterListener then calls getHost(),
// isSecure() and getPort() through RequestContext::fromRequest
// (vendor/symfony/routing/RequestContext.php lines 78-90). It gives the
// error that the first of them throws.
func (t *trust) checkRouting(r *http.Request) error {
	if t.fromTrustedProxy() {
		ip := t.remoteAddr
		if _, conflict := t.trustedValues(r, hdrFor, &ip); conflict {
			return errConflicting
		}
	}
	if _, err := t.host(r); err != nil {
		return err
	}
	if !t.fromTrustedProxy() {
		return nil
	}
	if _, conflict := t.trustedValues(r, hdrProto, nil); conflict {
		return errConflicting
	}
	if _, conflict := t.trustedValues(r, hdrPort, nil); conflict {
		return errConflicting
	}
	return nil
}

// ClientIP gives the Symfony getClientIp() result under the Trust rules.
func ClientIP(r *http.Request) string { return trustOf(r).clientIP(r) }

// IsSecure gives the Symfony isSecure() result under the Trust rules.
func IsSecure(r *http.Request) bool { return trustOf(r).isSecure(r) }

// Host gives the Symfony getHost() result under the Trust rules. It is ""
// when the host is invalid or not trusted (the middleware stack rejects
// such requests before they reach a handler).
func Host(r *http.Request) string {
	h, _ := trustOf(r).host(r)
	return h
}
