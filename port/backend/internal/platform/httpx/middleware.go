package httpx

import (
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"mauticgo/internal/platform/config"
)

// trustMiddleware copies TrustMiddleware (priority 0, the outermost PHP
// middleware, app/middlewares/TrustMiddleware.php lines 26-39). It builds
// the trust state of the request from the config.
func trustMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t, err := newTrust(r)
		if err != nil {
			// PHP throws a TypeError here, outside CatchExceptionMiddleware.
			// The ErrorHandler then writes the offline page.
			Error(w, r, err)
			return
		}
		if s := stateOf(r); s != nil {
			s.trust = t
		}
		next.ServeHTTP(w, r)
	})
}

// routingCheck is the innermost layer. It makes the Symfony checks that
// RouterListener makes on every request inside the kernel (getHost,
// isSecure, getPort), so a bad or untrusted Host and conflicting forwarded
// headers give the same response as PHP. As in PHP, the CORS and HSTS
// headers stay on that response.
func routingCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := trustOf(r).checkRouting(r); err != nil {
			requestError(w, r, err)
			return
		}
		// Symfony routes on getMethod(), so a valid X-HTTP-Method-Override
		// picks the route. CORS has already rejected a bad override.
		if rctx := chi.RouteContext(r.Context()); rctx != nil {
			rctx.RouteMethod = requestMethod(r)
		}
		next.ServeHTTP(w, r)
	})
}

// catchException copies CatchExceptionMiddleware (priority 100,
// app/middlewares/CatchExceptionMiddleware.php lines 19-30): a panic in an
// inner layer gives the 500 error page. Go handlers report errors with
// Error; a panic is the Go form of an uncaught PHP exception.
func catchException(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer recoverTo(w, r)
		next.ServeHTTP(w, r)
	})
}

// recovery is the Go-only safety net just inside the request context. It
// catches a panic in the PHP-copy middlewares themselves.
func recovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer recoverTo(w, r)
		next.ServeHTTP(w, r)
	})
}

// recoverTo writes the 500 error page for a panic. http.ErrAbortHandler is
// passed on, as net/http wants.
func recoverTo(w http.ResponseWriter, r *http.Request) {
	v := recover()
	if v == nil {
		return
	}
	if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
		panic(v)
	}
	Error(w, r, &panicError{value: v, stack: debug.Stack()})
}

// hsts copies HSTSMiddleware (priority 900, app/middlewares/HSTSMiddleware.php
// lines 26-52). PHP reads the config when the middleware is built; Go reads
// it per request, as the config can reload.
func hsts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value, ok, err := hstsValue(r)
		if err != nil {
			Error(w, r, err)
			return
		}
		if ok {
			if s := stateOf(r); s != nil {
				s.rw.addHook(func(h http.Header) { h.Set("Strict-Transport-Security", value) })
			}
		}
		next.ServeHTTP(w, r)
	})
}

// hstsValue gives the Strict-Transport-Security value, or false when the
// header must not be set. An error is where PHP throws.
func hstsValue(r *http.Request) (string, bool, error) {
	flag := func(key string) bool {
		v, ok := fileValue(r, key)
		return ok && config.Truthy(v)
	}
	// The constructor assigns $config['headers_sts_expire_time'] ?? 60 to
	// an int property under strict_types=1, so any other type is a
	// TypeError for every request, even with headers_sts off.
	expire := int64(60)
	if v, ok := fileValue(r, "headers_sts_expire_time"); ok && v != nil {
		n, isInt := v.(int64)
		if !isInt {
			return "", false, fmt.Errorf("httpx: config headers_sts_expire_time must be int, got %s", config.TypeName(v))
		}
		expire = n
	}
	if !flag("headers_sts") || expire == 0 {
		return "", false, nil
	}
	value := "max-age=" + itoa(expire)
	if flag("headers_sts_subdomains") {
		value += "; includeSubDomains"
	}
	if flag("headers_sts_preload") {
		value += "; preload"
	}
	return value, true, nil
}

func itoa(n int64) string {
	s, _ := config.ToPHPString(n)
	return s
}

// corsHeaderList is CORSMiddleware::$corsHeaders without the origin
// (app/middlewares/CORSMiddleware.php lines 15-21), in PHP order.
var corsHeaderList = [...][2]string{
	{"Access-Control-Allow-Headers", "Origin, X-Requested-With, Content-Type, Authorization"},
	{"Access-Control-Allow-Methods", "PUT, GET, POST, DELETE, OPTIONS"},
	{"Access-Control-Allow-Credentials", "true"},
	{"Access-Control-Max-Age", "36000"},
}

// cors copies CORSMiddleware (priority 1000, the innermost PHP middleware,
// app/middlewares/CORSMiddleware.php lines 37-69).
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowOrigin, valid, vary := corsOrigin(r)
		set := func(h http.Header) {
			h.Set("Access-Control-Allow-Origin", allowOrigin)
			for _, kv := range corsHeaderList {
				h.Set(kv[0], kv[1])
			}
			if vary {
				h.Set("Vary", "Origin")
			}
		}

		// getMethod() throws for a bad override. The exception leaves CORS
		// and HSTS and CatchException turns it into the 500 response.
		if !methodOverrideValid(r) {
			Error(w, r, fmt.Errorf("%w: invalid HTTP method override", errSuspicious))
			return
		}
		if requestMethod(r) == http.MethodOptions {
			_, hasACRH := r.Header["Access-Control-Request-Headers"]
			_, hasOrigin := r.Header["Origin"]
			if valid && hasACRH && hasOrigin {
				set(w.Header())
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if isXMLHTTPRequest(r) {
			if s := stateOf(r); s != nil {
				s.rw.addHook(set)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// requestMethod is Request::getMethod() with http_method_override on:
// a POST with X-HTTP-Method-Override takes that method, unless it is GET,
// HEAD, CONNECT or TRACE. Mautic does not enable the _method parameter.
func requestMethod(r *http.Request) string {
	m := strings.ToUpper(r.Method)
	if m != http.MethodPost {
		return m
	}
	o, _ := phpHeader(r, "X-Http-Method-Override")
	if o == "" {
		return m
	}
	o = strings.ToUpper(o)
	switch o {
	case "GET", "HEAD", "CONNECT", "TRACE":
		return m
	}
	if strings.Trim(o, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return m // Symfony throws here; cors rejects the request first
	}
	return o
}

// methodOverrideValid reports if getMethod() does not throw
// SuspiciousOperationException('Invalid HTTP method override.').
func methodOverrideValid(r *http.Request) bool {
	if strings.ToUpper(r.Method) != http.MethodPost {
		return true
	}
	o, _ := phpHeader(r, "X-Http-Method-Override")
	o = strings.ToUpper(o)
	switch o {
	case "", "GET", "HEAD", "CONNECT", "TRACE":
		return true
	}
	return strings.Trim(o, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == ""
}

// isXMLHTTPRequest is Request::isXmlHttpRequest().
func isXMLHTTPRequest(r *http.Request) bool {
	v, _ := phpHeader(r, "X-Requested-With")
	return v == "XMLHttpRequest"
}

// corsOrigin copies CORSMiddleware::getAllowOriginHeaderValue (lines 75-106).
// It gives the Access-Control-Allow-Origin value, if the origin is valid,
// and if the "Vary: Origin" header must be set (wildcard path only).
func corsOrigin(r *http.Request) (allow string, valid, vary bool) {
	origin, hasOrigin := phpHeader(r, "Origin")

	restrict := true
	if v, ok := fileValue(r, "cors_restrict_domains"); ok {
		restrict = config.Truthy(v)
	}
	domains := corsDomains(r)

	// in_array($origin, $domains) is a loose == compare.
	if !restrict {
		return origin, true, false
	}
	var originVal config.Value
	if hasOrigin {
		originVal = origin
	}
	for _, d := range domains {
		if looseEqual(originVal, d) {
			return origin, true, false
		}
	}

	if !hasOrigin {
		return "", false, false
	}
	for _, d := range domains {
		pat, err := config.ToPHPString(d)
		if err != nil {
			continue // fnmatch() with an array throws TypeError; skip it
		}
		if fnmatchCasefold(pat, origin) {
			return origin, true, true
		}
	}
	return "", false, false
}

// corsDomains is (array) $config['cors_valid_domains'].
func corsDomains(r *http.Request) []config.Value {
	v, ok := fileValue(r, "cors_valid_domains")
	if !ok || v == nil {
		return nil
	}
	a, isArr := v.(*config.Array)
	if !isArr {
		return []config.Value{v}
	}
	var out []config.Value
	a.Each(func(_ config.Key, item config.Value) { out = append(out, item) })
	return out
}

// looseEqual is PHP 8 "==" between the Origin header (a string or null)
// and a config value.
func looseEqual(origin config.Value, d config.Value) bool {
	if origin == nil {
		switch x := d.(type) {
		case nil:
			return true
		case bool:
			return !x
		case string:
			return x == ""
		case int64:
			return x == 0
		case float64:
			return x == 0
		case *config.Array:
			return x.Len() == 0
		}
		return false
	}
	s := origin.(string)
	switch x := d.(type) {
	case nil:
		return s == ""
	case bool:
		return config.Truthy(s) == x
	case string:
		return phpStringEqual(s, x)
	case int64, float64:
		// PHP 8: a numeric string compares as a number, else as strings.
		f, ok := phpNumeric(s)
		if !ok {
			ds, _ := config.ToPHPString(x)
			return s == ds
		}
		if n, isInt := x.(int64); isInt {
			return f == float64(n)
		}
		return f == x.(float64)
	}
	return false // array == string is false
}

// phpStringEqual is "==" between two strings: numeric strings compare as
// numbers ("1e1" == "10"), others byte by byte.
func phpStringEqual(a, b string) bool {
	if a == b {
		return true
	}
	fa, okA := phpNumeric(a)
	fb, okB := phpNumeric(b)
	return okA && okB && fa == fb
}

// phpNumeric reports if s is a PHP numeric string (leading whitespace and
// trailing whitespace allowed) and gives its value.
func phpNumeric(s string) (float64, bool) {
	t := strings.TrimLeft(s, " \t\n\r\v\f")
	t = strings.TrimRight(t, " \t\n\r\v\f")
	if t == "" {
		return 0, false
	}
	i := 0
	if t[i] == '+' || t[i] == '-' {
		i++
	}
	digits := 0
	for i < len(t) && t[i] >= '0' && t[i] <= '9' {
		i++
		digits++
	}
	if i < len(t) && t[i] == '.' {
		i++
		for i < len(t) && t[i] >= '0' && t[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return 0, false
	}
	if i < len(t) && (t[i] == 'e' || t[i] == 'E') {
		j := i + 1
		if j < len(t) && (t[j] == '+' || t[j] == '-') {
			j++
		}
		k := j
		for k < len(t) && t[k] >= '0' && t[k] <= '9' {
			k++
		}
		if k > j {
			i = k
		}
	}
	if i != len(t) {
		return 0, false
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	return f, true
}

// fnmatchCasefold is fnmatch($pattern, $s, FNM_CASEFOLD) of glibc: "*", "?",
// "[...]" (with "!" or "^" negation and ranges) and "\" escapes. With no
// FNM_PATHNAME and no FNM_PERIOD, "/" and "." are plain characters.
func fnmatchCasefold(pattern, s string) bool {
	return fnmatch(strings.ToLower(pattern), strings.ToLower(s))
}

// fnmatch backtracks only to the last "*", as a later "*" can match all
// that an earlier one can. The time is O(len(p)*len(s)), so a crafted
// Origin cannot make it slow.
func fnmatch(p, s string) bool {
	starP, starS := "", ""
	star := false
	for {
		if p != "" && p[0] == '*' {
			for p != "" && p[0] == '*' {
				p = p[1:]
			}
			if p == "" {
				return true
			}
			starP, starS, star = p, s, true
			continue
		}
		if p == "" && s == "" {
			return true
		}
		if np, ns, ok := matchOne(p, s); ok {
			p, s = np, ns
			continue
		}
		if !star || starS == "" {
			return false
		}
		_, n := utf8.DecodeRuneInString(starS)
		starS = starS[n:]
		p, s = starP, starS
	}
}

// matchOne matches the first pattern item of p (not "*") against the start
// of s. It gives the rest of both.
func matchOne(p, s string) (string, string, bool) {
	if p == "" || s == "" {
		return p, s, false
	}
	c, n := utf8.DecodeRuneInString(s)
	switch p[0] {
	case '?':
		return p[1:], s[n:], true
	case '[':
		ok, rest, isClass := matchClass(p, c)
		if !isClass {
			// No closing "]": "[" is a plain character.
			return p[1:], s[1:], s[0] == '['
		}
		return rest, s[n:], ok
	case '\\':
		if len(p) == 1 {
			return p, s, false // glibc: a trailing "\\" never matches
		}
		p = p[1:]
	}
	pc, pn := utf8.DecodeRuneInString(p)
	return p[pn:], s[n:], pc == c
}

// matchClass matches c against the bracket expression at the start of p.
// isClass is false when p has no closing "]".
func matchClass(p string, c rune) (ok bool, rest string, isClass bool) {
	i := 1
	negate := false
	if i < len(p) && (p[i] == '!' || p[i] == '^') {
		negate = true
		i++
	}
	first := true
	for i < len(p) {
		if p[i] == ']' && !first {
			return ok != negate, p[i+1:], true
		}
		first = false
		lo, n := utf8.DecodeRuneInString(p[i:])
		if p[i] == '\\' && i+1 < len(p) {
			lo, n = utf8.DecodeRuneInString(p[i+1:])
			n++
		}
		i += n
		hi := lo
		if i+1 < len(p) && p[i] == '-' && p[i+1] != ']' {
			var m int
			hi, m = utf8.DecodeRuneInString(p[i+1:])
			if p[i+1] == '\\' && i+2 < len(p) {
				hi, m = utf8.DecodeRuneInString(p[i+2:])
				m++
			}
			i += 1 + m
		}
		if lo <= c && c <= hi {
			ok = true
		}
	}
	return false, "", false
}
