package httpx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"mauticgo/internal/platform/config"
)

func routes(r chi.Router) {
	r.Get("/ok", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	r.Get("/empty", func(http.ResponseWriter, *http.Request) {})
	r.Put("/put", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("put")) })
	r.Get("/panic", func(http.ResponseWriter, *http.Request) { panic("boom secret") })
	r.Get("/err", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Handler", "1")
		Error(w, r, errors.New("db down secret"))
	})
	r.Get("/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Client-Ip", ClientIP(r))
		w.Header().Set("X-Host", Host(r))
		if IsSecure(r) {
			w.Header().Set("X-Secure", "1")
		}
		w.Header().Set("X-Id", RequestID(r))
		Logger(r).Info("in handler")
	})
}

func TestBackendHeaderEverywhere(t *testing.T) {
	mux := newTestMux(t, loadConfig(t, ""), nil, routes)
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/ok", 200}, {"/empty", 200}, {"/missing", 404}, {"/panic", 500}, {"/err", 500},
	} {
		rec := do(mux, "GET", tc.path, "", nil)
		if rec.Code != tc.status {
			t.Errorf("%s: status %d, want %d", tc.path, rec.Code, tc.status)
		}
		if got := rec.Header().Get("X-Mautic-Backend"); got != "go" {
			t.Errorf("%s: X-Mautic-Backend %q", tc.path, got)
		}
		if rec.Header().Get("X-Request-Id") == "" {
			t.Errorf("%s: no X-Request-Id", tc.path)
		}
	}
	// 405 passes through the stack too.
	if rec := do(mux, "POST", "/ok", "", nil); rec.Code != 405 || rec.Header().Get("X-Mautic-Backend") != "go" {
		t.Errorf("405: %d %q", rec.Code, rec.Header().Get("X-Mautic-Backend"))
	}
	// Routing uses the effective method, as Symfony does.
	if rec := do(mux, "POST", "/put", "", map[string]string{"X-Http-Method-Override": "put"}); rec.Code != 200 || rec.Body.String() != "put" {
		t.Errorf("POST override PUT: %d %q, want 200 put", rec.Code, rec.Body.String())
	}
	if rec := do(mux, "POST", "/ok", "", map[string]string{"X-Http-Method-Override": "PUT"}); rec.Code != 405 {
		t.Errorf("POST override PUT on GET route: %d, want 405", rec.Code)
	}
	if rec := do(mux, "POST", "/ok", "", map[string]string{"X-Http-Method-Override": "GET"}); rec.Code != 405 {
		t.Errorf("POST override GET is ignored: %d, want 405", rec.Code)
	}
}

func TestStackWithoutRoutes(t *testing.T) {
	mux := New(Options{Config: func() *config.Config { return nil }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, nil)
	w := do(mux, "GET", "/nothing", "", nil)
	if w.Code != http.StatusNotFound || w.Header().Get("X-Mautic-Backend") != "go" || w.Header().Get("X-Request-Id") == "" {
		t.Errorf("no routes: %d %v", w.Code, w.Header())
	}
}

func TestRequestID(t *testing.T) {
	var log testLog
	mux := newTestMux(t, nil, log.logger(), routes)
	long := strings.Repeat("a", 128)
	for _, tc := range []struct {
		in   string
		keep bool
	}{
		{"abcd1234", true},
		{"A.b_c:d-e1", true},
		{long, true},
		{long + "a", false},
		{"short", false},
		{"has space1", false},
		{"bad/slash1", false},
		{"", false},
	} {
		hdr := map[string]string{}
		if tc.in != "" {
			hdr["X-Request-Id"] = tc.in
		}
		rec := do(mux, "GET", "/info", "", hdr)
		got := rec.Header().Get("X-Request-Id")
		if got != rec.Header().Get("X-Id") {
			t.Errorf("%q: header %q, RequestID %q", tc.in, got, rec.Header().Get("X-Id"))
		}
		if tc.keep && got != tc.in {
			t.Errorf("%q: got %q, want kept", tc.in, got)
		}
		if !tc.keep && (got == tc.in || !validRequestID(got)) {
			t.Errorf("%q: got %q, want a new valid id", tc.in, got)
		}
	}
	out := log.buf.String()
	if !strings.Contains(out, "msg=\"in handler\" request_id=abcd1234") {
		t.Errorf("request logger has no request_id:\n%s", out)
	}
	if !strings.Contains(out, "msg=\"http request\" request_id=abcd1234 method=GET path=/info status=200") {
		t.Errorf("no access log line:\n%s", out)
	}
}

func TestLoggerOutsideStack(t *testing.T) {
	r, _ := http.NewRequest("GET", "/", nil)
	if Logger(r) == nil || RequestID(r) != "" {
		t.Fatal("Logger must never be nil; RequestID must be empty")
	}
}

func TestPanicAndError(t *testing.T) {
	var log testLog
	mux := newTestMux(t, loadConfig(t, ""), log.logger(), routes)
	for _, tc := range []struct {
		name, path string
		hdr        map[string]string
		json       bool
	}{
		{"panic html", "/panic", nil, false},
		{"panic ajax", "/panic", map[string]string{"X-Requested-With": "XMLHttpRequest"}, true},
		{"error html", "/err", nil, false},
		{"error accept json", "/err", map[string]string{"Accept": "application/json"}, true},
		{"accept list is html", "/err", map[string]string{"Accept": "application/json, text/html"}, false},
		{"xrw other value is html", "/err", map[string]string{"X-Requested-With": "fetch"}, false},
	} {
		rec := do(mux, "GET", tc.path, "", tc.hdr)
		body := rec.Body.String()
		if rec.Code != 500 {
			t.Errorf("%s: status %d", tc.name, rec.Code)
		}
		if strings.Contains(body, "secret") {
			t.Errorf("%s: body holds the Go error", tc.name)
		}
		if rec.Header().Get("X-Handler") != "" {
			t.Errorf("%s: handler header kept", tc.name)
		}
		if tc.json {
			if body != offlineJSON || rec.Header().Get("Content-Type") != "application/json" {
				t.Errorf("%s: got %q %q", tc.name, rec.Header().Get("Content-Type"), body)
			}
		} else if !bytes.Equal(rec.Body.Bytes(), offlinePage) || rec.Header().Get("Content-Type") != "text/html; charset=UTF-8" {
			t.Errorf("%s: not the offline page (%q)", tc.name, rec.Header().Get("Content-Type"))
		}
	}
	if !strings.Contains(log.buf.String(), "boom secret") || !strings.Contains(log.buf.String(), "db down secret") {
		t.Error("errors not logged")
	}
}

func TestOfflinePageMatchesTwig(t *testing.T) {
	// Spot check of the rendered page (the file is byte-identical to a
	// Twig render on the PHP reference app).
	p := string(offlinePage)
	for _, want := range []string{
		`<title>Site is offline</title>`,
		`href="/app/assets/images/favicon.ico"`,
		`href="/media/css/offline.css"`,
		`<div>The site is currently offline due to encountering an error. If the problem persists, please contact the system administrator.</div>`,
	} {
		if !strings.Contains(p, want) {
			t.Errorf("offline page has no %q", want)
		}
	}
	if len(offlinePage) != 1257 {
		t.Errorf("offline page is %d bytes, PHP gives 1257", len(offlinePage))
	}
}

// TestMiddlewareOrder checks the layer order with a config where each layer
// shows. Trust runs before the handler. HSTS and CORS set headers on the
// response of the inner layers. CatchException is outside HSTS and CORS, so
// its new 500 Response has none of their headers, as in PHP.
func TestMiddlewareOrder(t *testing.T) {
	cfg := loadConfig(t, `'headers_sts' => true, 'cors_restrict_domains' => false, 'trusted_proxies' => ['10.0.0.1']`)
	mux := newTestMux(t, cfg, nil, routes)
	xhr := map[string]string{"X-Requested-With": "XMLHttpRequest", "Origin": "http://o.test", "X-Forwarded-For": "1.2.3.4"}

	rec := do(mux, "GET", "/info", "10.0.0.1:5000", xhr)
	if rec.Header().Get("Strict-Transport-Security") != "max-age=60" {
		t.Errorf("HSTS missing on handler response")
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://o.test" {
		t.Errorf("CORS missing on handler response")
	}
	if rec.Header().Get("X-Client-Ip") != "1.2.3.4" {
		t.Errorf("Trust did not run before the handler: %q", rec.Header().Get("X-Client-Ip"))
	}

	// A panic is caught by CatchException (100), which is outside HSTS (900)
	// and CORS (1000): its new Response has none of their headers.
	rec = do(mux, "GET", "/panic", "10.0.0.1:5000", xhr)
	if rec.Code != 500 || rec.Header().Get("Strict-Transport-Security") != "" || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("panic: %d %v", rec.Code, rec.Header())
	}

	// 404 from the router is inside all layers: it gets HSTS and CORS.
	rec = do(mux, "GET", "/missing", "10.0.0.1:5000", xhr)
	if rec.Code != 404 || rec.Header().Get("Strict-Transport-Security") == "" || rec.Header().Get("Access-Control-Allow-Origin") == "" {
		t.Errorf("404: %d %v", rec.Code, rec.Header())
	}

	// OPTIONS is answered by CORS (innermost PHP layer), so HSTS is still set.
	rec = do(mux, "OPTIONS", "/ok", "", map[string]string{"Origin": "http://o.test", "Access-Control-Request-Headers": "x"})
	if rec.Code != 204 || rec.Header().Get("Strict-Transport-Security") != "max-age=60" {
		t.Errorf("OPTIONS: %d %v", rec.Code, rec.Header())
	}
}

func TestServeShutsDownOnCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hi")) })
	go func() { done <- serveListener(ctx, ln, h, nil) }()

	resp, err := http.Get("http://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(b) != "hi" {
		t.Fatalf("body %q", b)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve gave %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not stop")
	}
}

func TestServeListenError(t *testing.T) {
	if err := Serve(context.Background(), "bad::addr::", http.NotFoundHandler(), nil); err == nil {
		t.Fatal("want a listen error")
	}
}
