package httpx

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCORS(t *testing.T) {
	const domains = `'cors_valid_domains' => ['http://exact.test', 'https://*.wild.test', 'HTTP://CASE.TEST', '10', 'http://?.q.test', 'http://[ab].set.test']`
	acrh := "Access-Control-Request-Headers"
	for _, tc := range []struct {
		name, cfg, method, origin string
		hdr                       map[string]string
		status                    int
		allow                     *string // nil: no CORS headers
		vary                      bool
	}{
		{name: "exact xhr", cfg: domains, origin: "http://exact.test", allow: ptr("http://exact.test")},
		{name: "wildcard sets Vary", cfg: domains, origin: "https://a.wild.test", allow: ptr("https://a.wild.test"), vary: true},
		{name: "wildcard case fold", cfg: domains, origin: "HTTPS://A.WILD.TEST", allow: ptr("HTTPS://A.WILD.TEST"), vary: true},
		{name: "exact compare is case sensitive, fnmatch path folds", cfg: domains, origin: "http://case.test", allow: ptr("http://case.test"), vary: true},
		{name: "question mark", cfg: domains, origin: "http://x.q.test", allow: ptr("http://x.q.test"), vary: true},
		{name: "bracket set", cfg: domains, origin: "http://b.set.test", allow: ptr("http://b.set.test"), vary: true},
		{name: "loose compare numeric", cfg: domains, origin: "1e1", allow: ptr("1e1")},
		{name: "not allowed gives empty origin", cfg: domains, origin: "http://evil.test", allow: ptr("")},
		{name: "wildcard needs a host part", cfg: domains, origin: "https://wild.test", allow: ptr("")},
		{name: "no origin header", cfg: domains, allow: ptr("")},
		{name: "restrict off echoes origin", cfg: `'cors_restrict_domains' => false`, origin: "http://any.test", allow: ptr("http://any.test")},
		{name: "default config restricts", origin: "http://any.test", allow: ptr("")},
		{name: "string domain casts to array", cfg: `'cors_valid_domains' => 'http://one.test'`, origin: "http://one.test", allow: ptr("http://one.test")},
		{name: "not xhr gets no headers", cfg: domains, origin: "http://exact.test", hdr: map[string]string{"X-Requested-With": "no"}},
		{name: "OPTIONS valid", cfg: domains, method: "OPTIONS", origin: "http://exact.test", hdr: map[string]string{acrh: "x"}, status: 204, allow: ptr("http://exact.test")},
		{name: "OPTIONS wildcard Vary", cfg: domains, method: "OPTIONS", origin: "https://a.wild.test", hdr: map[string]string{acrh: "x"}, status: 204, allow: ptr("https://a.wild.test"), vary: true},
		{name: "OPTIONS no ACRH", cfg: domains, method: "OPTIONS", origin: "http://exact.test", status: 204},
		{name: "OPTIONS bad origin", cfg: domains, method: "OPTIONS", origin: "http://evil.test", hdr: map[string]string{acrh: "x"}, status: 204},
		{name: "POST override to OPTIONS", cfg: domains, method: "POST", origin: "http://exact.test", hdr: map[string]string{acrh: "x", "X-Http-Method-Override": "options"}, status: 204, allow: ptr("http://exact.test")},
		{name: "bad override is 500", cfg: domains, method: "POST", origin: "http://exact.test", hdr: map[string]string{"X-Http-Method-Override": "FO O"}, status: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := newTestMux(t, loadConfig(t, tc.cfg), nil, routes)
			method := tc.method
			if method == "" {
				method = "GET"
			}
			hdr := map[string]string{"X-Requested-With": "XMLHttpRequest"}
			if method == "OPTIONS" {
				delete(hdr, "X-Requested-With")
			}
			if tc.origin != "" {
				hdr["Origin"] = tc.origin
			}
			for k, v := range tc.hdr {
				hdr[k] = v
			}
			rec := do(mux, method, "/ok", "", hdr)
			want := tc.status
			if want == 0 {
				want = 200
			}
			if rec.Code != want {
				t.Fatalf("status %d, want %d", rec.Code, want)
			}
			h := rec.Header()
			vals, has := h["Access-Control-Allow-Origin"]
			if tc.allow == nil {
				if has || h.Get("Access-Control-Allow-Methods") != "" {
					t.Fatalf("want no CORS headers, got %v", h)
				}
				return
			}
			if !has || vals[0] != *tc.allow {
				t.Fatalf("Allow-Origin %v, want %q", vals, *tc.allow)
			}
			for _, kv := range corsHeaderList {
				if h.Get(kv[0]) != kv[1] {
					t.Errorf("%s = %q", kv[0], h.Get(kv[0]))
				}
			}
			if (h.Get("Vary") == "Origin") != tc.vary {
				t.Errorf("Vary %q, want %v", h.Get("Vary"), tc.vary)
			}
		})
	}
}

func ptr(s string) *string { return &s }

// TestHSTS copies app/middlewares/Tests/HSTSMiddlewareTest.php and the
// constructor rules of HSTSMiddleware.php lines 29-34.
func TestHSTS(t *testing.T) {
	for _, tc := range []struct {
		name, cfg, want string
	}{
		{"enabled", `'headers_sts' => true`, "max-age=60"},
		{"disabled", `'headers_sts' => false`, ""},
		{"not set", ``, ""},
		{"truthy string", `'headers_sts' => '1'`, "max-age=60"},
		{"falsy string", `'headers_sts' => '0'`, ""},
		{"include subdomains", `'headers_sts' => true, 'headers_sts_subdomains' => true`, "max-age=60; includeSubDomains"},
		{"subdomains disabled", `'headers_sts' => true, 'headers_sts_subdomains' => false`, "max-age=60"},
		{"preload", `'headers_sts' => true, 'headers_sts_preload' => true`, "max-age=60; preload"},
		{"preload disabled", `'headers_sts' => true, 'headers_sts_preload' => false`, "max-age=60"},
		{"all", `'headers_sts' => true, 'headers_sts_subdomains' => 1, 'headers_sts_preload' => 1, 'headers_sts_expire_time' => 12345`, "max-age=12345; includeSubDomains; preload"},
		{"expire time", `'headers_sts' => true, 'headers_sts_expire_time' => 12345`, "max-age=12345"},
		{"expire time null uses 60", `'headers_sts' => true, 'headers_sts_expire_time' => null`, "max-age=60"},
		{"expire time zero", `'headers_sts' => true, 'headers_sts_expire_time' => 0`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := newTestMux(t, loadConfig(t, tc.cfg), nil, routes)
			for _, path := range []string{"/ok", "/empty", "/missing"} {
				rec := do(mux, "GET", path, "", nil)
				if got := rec.Header().Get("Strict-Transport-Security"); got != tc.want {
					t.Errorf("%s: got %q, want %q", path, got, tc.want)
				}
			}
		})
	}

	// A non-int expire time is a TypeError in the PHP constructor
	// (strict_types=1): every request gets the 500 page.
	mux := newTestMux(t, loadConfig(t, `'headers_sts' => true, 'headers_sts_expire_time' => '100'`), nil, routes)
	if rec := do(mux, "GET", "/ok", "", nil); rec.Code != 500 {
		t.Errorf("string expire time: status %d, want 500", rec.Code)
	}
}

func TestTrust(t *testing.T) {
	fwd := map[string]string{"X-Forwarded-For": "1.1.1.1", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "front.test:8443"}
	merge := func(a, b map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range a {
			out[k] = v
		}
		for k, v := range b {
			out[k] = v
		}
		return out
	}
	for _, tc := range []struct {
		name, cfg, remote, path string
		hdr                     map[string]string
		status                  int
		ip, host                string
		secure                  bool
	}{
		{name: "no proxies ignores forwarded", remote: "10.0.0.1:1", hdr: merge(fwd, map[string]string{"Host": "app.test"}), ip: "10.0.0.1", host: "app.test"},
		{name: "untrusted remote ignores forwarded", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "10.0.0.2:1", hdr: merge(fwd, map[string]string{"Host": "app.test"}), ip: "10.0.0.2", host: "app.test"},
		{name: "trusted remote uses forwarded", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "10.0.0.1:1", hdr: merge(fwd, map[string]string{"Host": "app.test"}), ip: "1.1.1.1", host: "front.test", secure: true},
		{name: "CIDR proxy", cfg: `'trusted_proxies' => ['10.0.0.0/8']`, remote: "10.9.9.9:1", hdr: fwd, ip: "1.1.1.1", host: "front.test", secure: true},
		{name: "chain skips trusted hops", cfg: `'trusted_proxies' => ['10.0.0.0/8']`, remote: "10.0.0.1:1", hdr: map[string]string{"X-Forwarded-For": "9.9.9.9, 2.2.2.2, 10.0.0.5"}, ip: "2.2.2.2", host: "example.com"},
		{name: "all trusted gives first trusted", cfg: `'trusted_proxies' => ['10.0.0.0/8']`, remote: "10.0.0.1:1", hdr: map[string]string{"X-Forwarded-For": "10.0.0.7, 10.0.0.5"}, ip: "10.0.0.7", host: "example.com"},
		{name: "invalid entries dropped", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "10.0.0.1:1", hdr: map[string]string{"X-Forwarded-For": "junk, 3.3.3.3:80"}, ip: "3.3.3.3", host: "example.com"},
		{name: "REMOTE_ADDR keyword", cfg: `'trusted_proxies' => ['REMOTE_ADDR']`, remote: "8.8.8.8:1", hdr: fwd, ip: "1.1.1.1", host: "front.test", secure: true},
		{name: "PRIVATE_SUBNETS keyword", cfg: `'trusted_proxies' => ['PRIVATE_SUBNETS']`, remote: "192.168.1.5:1", hdr: fwd, ip: "1.1.1.1", host: "front.test", secure: true},
		{name: "PRIVATE_SUBNETS ipv6", cfg: `'trusted_proxies' => ['PRIVATE_SUBNETS']`, remote: "[fd00::1]:1", hdr: fwd, ip: "1.1.1.1", host: "front.test", secure: true},
		{name: "PRIVATE_SUBNETS public remote", cfg: `'trusted_proxies' => ['PRIVATE_SUBNETS']`, remote: "8.8.8.8:1", hdr: fwd, ip: "8.8.8.8", host: "example.com"},
		{name: "private_ranges keyword", cfg: `'trusted_proxies' => ['private_ranges']`, remote: "172.16.0.1:1", hdr: fwd, ip: "1.1.1.1", host: "front.test", secure: true},
		{name: "proto off", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "10.0.0.1:1", hdr: map[string]string{"X-Forwarded-Proto": "http"}, ip: "10.0.0.1", host: "example.com"},
		{name: "proto ssl", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "10.0.0.1:1", hdr: map[string]string{"X-Forwarded-Proto": "SSL"}, ip: "10.0.0.1", host: "example.com", secure: true},
		{name: "Forwarded header", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "10.0.0.1:1", hdr: map[string]string{"Forwarded": `for="[2001:db8::1]:80";proto=https;host=fw.test`}, ip: "2001:db8::1", host: "fw.test", secure: true},
		{name: "Forwarded and XFF agree", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "10.0.0.1:1", hdr: map[string]string{"Forwarded": "for=4.4.4.4", "X-Forwarded-For": "4.4.4.4"}, ip: "4.4.4.4", host: "example.com"},
		{name: "Forwarded and XFF conflict on IP is 400 on api", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "10.0.0.1:1", path: "/api/x", hdr: map[string]string{"Forwarded": "for=4.4.4.4", "X-Forwarded-For": "5.5.5.5"}, status: 400},
		{name: "Forwarded and XFF conflict on IP from untrusted remote is ignored", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "8.8.8.8:1", hdr: map[string]string{"Forwarded": "for=4.4.4.4", "X-Forwarded-For": "5.5.5.5"}, ip: "8.8.8.8", host: "example.com"},
		{name: "Forwarded and XFH conflict is 400 on api", cfg: `'trusted_proxies' => ['10.0.0.1']`, remote: "10.0.0.1:1", path: "/api/x", hdr: map[string]string{"Forwarded": "host=a.test", "X-Forwarded-Host": "b.test"}, status: 400},
		{name: "trusted host matches", cfg: `'trusted_hosts' => ['^app\.test$']`, hdr: map[string]string{"Host": "APP.test:8080"}, ip: "192.0.2.1", host: "app.test"},
		{name: "trusted host regexp", cfg: `'trusted_hosts' => ['.*\.example\.org']`, hdr: map[string]string{"Host": "a.EXAMPLE.org"}, ip: "192.0.2.1", host: "a.example.org"},
		{name: "trusted host mismatch html is 500 page", cfg: `'trusted_hosts' => ['^app\.test$']`, hdr: map[string]string{"Host": "evil.test"}, status: 500},
		{name: "trusted host mismatch api is 400", cfg: `'trusted_hosts' => ['^app\.test$']`, path: "/api/contacts", hdr: map[string]string{"Host": "evil.test"}, status: 400},
		{name: "trusted host mismatch json accept is 400", cfg: `'trusted_hosts' => ['^app\.test$']`, hdr: map[string]string{"Host": "evil.test", "Accept": "text/html, application/json"}, status: 400},
		{name: "trusted host mismatch xhr is 500 json", cfg: `'trusted_hosts' => ['^app\.test$']`, hdr: map[string]string{"Host": "evil.test", "X-Requested-With": "XMLHttpRequest"}, status: 500},
		{name: "trusted host pattern Go cannot compile fails closed", cfg: `'trusted_hosts' => ['^(?=app)app\.test$']`, hdr: map[string]string{"Host": "evil.test"}, status: 500},
		{name: "invalid host is rejected", hdr: map[string]string{"Host": "1.2.3.999"}, status: 500},
		{name: "forwarded host checked against trusted hosts", cfg: `'trusted_proxies' => ['10.0.0.1'], 'trusted_hosts' => ['^app\.test$']`, remote: "10.0.0.1:1", hdr: map[string]string{"Host": "app.test", "X-Forwarded-Host": "evil.test"}, status: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := newTestMux(t, loadConfig(t, tc.cfg), nil, routes)
			path := tc.path
			if path == "" {
				path = "/info"
			}
			rec := do(mux, "GET", path, tc.remote, tc.hdr)
			want := tc.status
			if want == 0 {
				want = 200
			}
			if rec.Code != want {
				t.Fatalf("status %d, want %d (%s)", rec.Code, want, rec.Body.String())
			}
			if want != 200 {
				return
			}
			h := rec.Header()
			if h.Get("X-Client-Ip") != tc.ip || h.Get("X-Host") != tc.host || (h.Get("X-Secure") == "1") != tc.secure {
				t.Fatalf("ip %q host %q secure %q; want %q %q %v", h.Get("X-Client-Ip"), h.Get("X-Host"), h.Get("X-Secure"), tc.ip, tc.host, tc.secure)
			}
		})
	}
}

func TestTrustOutsideStack(t *testing.T) {
	r, _ := http.NewRequest("GET", "http://Host.Test:81/", nil)
	r.RemoteAddr = "7.7.7.7:1"
	r.Header.Set("X-Forwarded-For", "1.1.1.1")
	if ClientIP(r) != "7.7.7.7" || Host(r) != "host.test" || IsSecure(r) {
		t.Fatalf("got %q %q %v", ClientIP(r), Host(r), IsSecure(r))
	}
}

func TestCheckIP(t *testing.T) {
	for _, tc := range []struct {
		ip, rng string
		want    bool
	}{
		{"192.168.1.1", "192.168.1.1", true},
		{"192.168.1.1", "192.168.1.0/24", true},
		{"192.168.2.1", "192.168.1.0/24", false},
		{"1.2.3.4", "0.0.0.0/0", true},
		{"1.2.3.4", "1.2.3.4/33", false},
		{"1.2.3.4", "junk", false},
		{"2001:db8::1", "2001:db8::/32", true},
		{"2001:db9::1", "2001:db8::/32", false},
		{"2001:db8::1", "::/0", true},
		{"2001:db8::1", "2001:db8::1", true},
		{"::1", "127.0.0.1", false},
		{"1.2.3.4", "::1", false},
	} {
		if got := checkIP(tc.ip, []string{tc.rng}); got != tc.want {
			t.Errorf("checkIP(%q, %q) = %v", tc.ip, tc.rng, got)
		}
	}
}

func TestHostValidAndLiteral(t *testing.T) {
	for h, want := range map[string]bool{
		"example.com": true, "a_b-c.d.": true, "1.2.3.4": true, "1.2.3.999": false,
		"[::1]": true, "[::1": false, "a..b": false, "x*y": false, "foo.123": false,
	} {
		if hostValid(h) != want {
			t.Errorf("hostValid(%q) != %v", h, want)
		}
	}
	for p, want := range map[string]string{`^App\.Test$`: "app.test", `^a:b$`: "a:b"} {
		if got, ok := hostLiteral(p); !ok || got != want {
			t.Errorf("hostLiteral(%q) = %q %v", p, got, ok)
		}
	}
	for _, p := range []string{`app\.test`, `^a.b$`, `^\d$`, `^$`} {
		if _, ok := hostLiteral(p); ok {
			t.Errorf("hostLiteral(%q) must not be a literal", p)
		}
	}
}

// TestFnmatch checks fnmatch against PHP 8.4 fnmatch() results, taken in the
// reference container.
func TestFnmatch(t *testing.T) {
	for _, tc := range []struct {
		p, s string
		want bool
	}{
		{"*", "", true},
		{"*", "abc", true},
		{"a*", "abc", true},
		{"*c", "abc", true},
		{"a*c", "ac", true},
		{"a*c", "abcbc", true},
		{"a*b*c", "axbxbxc", true},
		{"a*b*c", "axbxbx", false},
		{"?", "", false},
		{"?", "a", true},
		{"??", "a", false},
		{"a?c", "abc", true},
		{"[abc]", "b", true},
		{"[!abc]", "b", false},
		{"[^abc]", "d", true},
		{"[a-c]x", "bx", true},
		{"[a-c]x", "dx", false},
		{"[", "[", true},
		{"[a", "[a", true},
		{"a[", "a[", true},
		{"\\*", "*", true},
		{"\\*", "a", false},
		{"a\\", "a\\", false},
		{"[]]", "]", true},
		{"[!]]", "a", true},
		{"[a-]", "-", true},
		{"http://*.example.com", "http://a.b.example.com", true},
		{"http://*.example.com", "http://example.com", false},
		{"*[x]*", "aaxaa", true},
		{"*?", "", false},
		{"*?", "a", true},
		{"*a*a*a*a*a*a*a*a*b", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", false},
		{"*.é*", "x.é", true},
		{"?", "é", true},
		{"[é]", "é", true},
		{"**a", "ba", true},
		{"*\\?", "x?", true},
		{"*\\?", "xy", false},
	} {
		if got := fnmatch(tc.p, tc.s); got != tc.want {
			t.Errorf("fnmatch(%q, %q) = %v, want %v", tc.p, tc.s, got, tc.want)
		}
	}
}

// TestFnmatchLinear makes sure a crafted pattern cannot take exponential time.
func TestFnmatchLinear(t *testing.T) {
	p := strings.Repeat("*a", 30) + "b"
	s := strings.Repeat("a", 4000)
	start := time.Now()
	if fnmatch(p, s) {
		t.Fatal("must not match")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v", d)
	}
}
