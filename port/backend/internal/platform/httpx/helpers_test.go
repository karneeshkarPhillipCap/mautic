package httpx

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"mauticgo/internal/platform/config"
)

// fakeRoot writes a minimal Mautic install, as fakeRoot in the config
// package tests does. local is the body of config/local.php after "<?php".
func fakeRoot(t *testing.T, local string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"composer.json":                  `{"extra": {"public-dir": "."}}`,
		"app/composer.json":              `{}`,
		"app/plugins/.keep":              "",
		"plugins/FooBundle/Config/.keep": "",
		".env":                           "APP_ENV=prod\nAPP_DEBUG=0\n",
		"app/bundles/CoreBundle/Config/config.php": `<?php
return [
    'parameters' => [
        'site_url'         => '',
        'trusted_hosts'    => [],
        'trusted_proxies'  => [],
        'cors_valid_domains' => [],
        'secret_key'       => 'temp',
        'tmp_path'         => '%kernel.project_dir%/var/tmp',
        'cache_path'       => '%kernel.project_dir%/var/cache',
        'log_path'         => '%kernel.project_dir%/var/logs',
    ],
];`,
	}
	if local != "" {
		files["config/local.php"] = "<?php\n" + local
	}
	for k, v := range files {
		f := filepath.Join(root, k)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// loadConfig gives a config whose local.php is "$parameters = [params];".
func loadConfig(t *testing.T, params string) *config.Config {
	t.Helper()
	local := ""
	if params != "" {
		local = "$parameters = [" + params + "];\n"
	}
	c, err := config.Load(fakeRoot(t, local), config.LoadOptions{Environ: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// testLog collects log output.
type testLog struct{ buf bytes.Buffer }

func (l *testLog) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(&l.buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// newTestMux builds the stack with cfg and the given routes.
func newTestMux(t *testing.T, cfg *config.Config, log *slog.Logger, build func(chi.Router)) http.Handler {
	t.Helper()
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return New(Options{Config: func() *config.Config { return cfg }, Logger: log}, func(r chi.Router) { r.Route("/", build) })
}

// do sends a request through h. remote is the RemoteAddr ("ip:port").
func do(h http.Handler, method, target, remote string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if remote != "" {
		req.RemoteAddr = remote
	}
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
