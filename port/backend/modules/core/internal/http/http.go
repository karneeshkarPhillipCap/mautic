// Package http holds the HTTP handlers of the core module.
package http

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"mauticgo/internal/platform/httpx"
	"mauticgo/modules/core/internal/domain"
	"mauticgo/modules/core/internal/service"
)

// Routes gives the routes of the /_go group.
func Routes(svc *service.Service) func(chi.Router) {
	return func(r chi.Router) {
		r.Get("/health", healthHandler(svc))
	}
}

// healthHandler answers 200 when all checks pass, else 503. The body never
// has error details; they go to the log.
func healthHandler(svc *service.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := domain.Health{Status: "ok", Checks: map[string]string{}}
		for _, c := range svc.Health(r.Context()) {
			if c.Err != nil {
				h.Status = "error"
				h.Checks[c.Name] = "error"
				httpx.Logger(r).Error("health check failed", "check", c.Name, "err", c.Err)
				continue
			}
			h.Checks[c.Name] = "ok"
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if h.Status != "ok" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(h)
	}
}
