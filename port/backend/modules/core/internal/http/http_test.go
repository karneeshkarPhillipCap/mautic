package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"mauticgo/internal/platform/module"
	"mauticgo/modules/core/internal/domain"
	"mauticgo/modules/core/internal/service"
)

type pinger struct{ err error }

func (p pinger) Ping(ctx context.Context) error {
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("no deadline")
	}
	return p.err
}

func TestHealth(t *testing.T) {
	cases := []struct {
		err    error
		code   int
		status string
	}{
		{nil, 200, "ok"},
		{errors.New("dial tcp 10.0.0.5:3306: secret detail"), 503, "error"},
	}
	for _, c := range cases {
		r := chi.NewRouter()
		r.Route("/_go", Routes(service.New(pinger{c.err}, module.BuildInfo{})))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/_go/health", nil))
		if w.Code != c.code {
			t.Errorf("code %d, want %d", w.Code, c.code)
		}
		if w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("headers %v", w.Header())
		}
		var h domain.Health
		if err := json.Unmarshal(w.Body.Bytes(), &h); err != nil {
			t.Fatal(err)
		}
		if h.Status != c.status || h.Checks["db"] != c.status {
			t.Errorf("body %s", w.Body)
		}
		if strings.Contains(w.Body.String(), "secret") {
			t.Errorf("error detail in body: %s", w.Body)
		}
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/_go/health", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST: %d", w.Code)
		}
	}
}
