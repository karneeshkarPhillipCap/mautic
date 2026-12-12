package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"time"

	"mauticgo/internal/platform/config"
)

// ctxKey is the context key type of this package.
type ctxKey struct{}

// reqState is the per-request data that the outermost middleware creates.
// Inner middlewares fill parts of it (for example trust) and outer code reads
// them after the inner handler returns. All use is on the request goroutine.
type reqState struct {
	id    string
	log   *slog.Logger
	rw    *recorder
	cfg   *config.Config // config snapshot for this request, may be nil
	trust *trust         // set by the Trust middleware, may be nil
}

func stateOf(r *http.Request) *reqState {
	s, _ := r.Context().Value(ctxKey{}).(*reqState)
	return s
}

// RequestID gives the id of the request, or "" outside the middleware stack.
func RequestID(r *http.Request) string {
	if s := stateOf(r); s != nil {
		return s.id
	}
	return ""
}

// Logger gives the request logger. It has the request_id attribute.
// Outside the middleware stack it gives slog.Default(). It is never nil.
func Logger(r *http.Request) *slog.Logger {
	if s := stateOf(r); s != nil && s.log != nil {
		return s.log
	}
	return slog.Default()
}

const (
	headerRequestID = "X-Request-Id"
	headerBackend   = "X-Mautic-Backend"
)

// validRequestID reports if id matches ^[A-Za-z0-9._:-]{8,128}$.
func validRequestID(id string) bool {
	if len(id) < 8 || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	return true
}

func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails on supported platforms
	return hex.EncodeToString(b[:])
}

// requestContext is the outermost middleware (Go only). It sets the request
// id, the request logger, the X-Mautic-Backend header and writes one access
// log line per request.
func requestContext(base *slog.Logger, cfgFn func() *config.Config) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			id := r.Header.Get(headerRequestID)
			if !validRequestID(id) {
				id = newRequestID()
			}
			rec := &recorder{ResponseWriter: w}
			st := &reqState{id: id, log: base.With("request_id", id), rw: rec}
			if cfgFn != nil {
				st.cfg = cfgFn()
			}
			w.Header().Set(headerBackend, "go")
			w.Header().Set(headerRequestID, id)
			r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, st))

			// The defer also runs when an aborted handler panics through here.
			defer func() {
				status := rec.status
				if status == 0 {
					status = http.StatusOK
				}
				st.log.LogAttrs(r.Context(), slog.LevelInfo, "http request",
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.Int("status", status),
					slog.Int64("bytes", rec.bytes),
					slog.String("client_ip", ClientIP(r)),
					slog.Duration("duration", time.Since(start)),
				)
			}()
			next.ServeHTTP(rec, r)
			// A handler that writes nothing gets an empty 200. Send it here so
			// that the header hooks run.
			if !rec.wrote {
				rec.WriteHeader(http.StatusOK)
			}
		})
	}
}

// recorder wraps the ResponseWriter. It records the status and the size,
// and runs header hooks just before the header is sent. The hooks copy the
// PHP middlewares that set headers on the Response after the inner kernel
// returns (CORS, HSTS).
type recorder struct {
	http.ResponseWriter
	status int
	bytes  int64
	wrote  bool
	hooks  []func(http.Header)
}

// addHook adds f. Hooks run in reverse order, so the hook of the innermost
// middleware runs first, as in the PHP stack.
func (rec *recorder) addHook(f func(http.Header)) { rec.hooks = append(rec.hooks, f) }

func (rec *recorder) WriteHeader(code int) {
	if rec.wrote {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		rec.ResponseWriter.WriteHeader(code) // informational, more headers follow
		return
	}
	rec.wrote = true
	rec.status = code
	h := rec.ResponseWriter.Header()
	for i := len(rec.hooks) - 1; i >= 0; i-- {
		rec.hooks[i](h)
	}
	rec.ResponseWriter.WriteHeader(code)
}

func (rec *recorder) Write(b []byte) (int, error) {
	if !rec.wrote {
		rec.WriteHeader(http.StatusOK)
	}
	n, err := rec.ResponseWriter.Write(b)
	rec.bytes += int64(n)
	return n, err
}

// Flush sends buffered data to the client when the inner writer can.
func (rec *recorder) Flush() {
	if !rec.wrote {
		rec.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(rec.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the inner writer.
func (rec *recorder) Unwrap() http.ResponseWriter { return rec.ResponseWriter }

// resetResponse drops all headers and hooks, as a new PHP Response does,
// but keeps the Go-only X-Mautic-Backend and X-Request-Id headers.
func resetResponse(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	keepBackend, keepID := h.Get(headerBackend), h.Get(headerRequestID)
	clear(h)
	if keepBackend != "" {
		h.Set(headerBackend, keepBackend)
	}
	if keepID != "" {
		h.Set(headerRequestID, keepID)
	}
	if s := stateOf(r); s != nil {
		s.rw.hooks = nil
	}
}

// headerStarted reports if the response header was already sent.
func headerStarted(r *http.Request) bool {
	s := stateOf(r)
	return s != nil && s.rw.wrote
}

// fileValue gives a raw config value as ConfigAwareTrait::getConfig() sees it.
func fileValue(r *http.Request, key string) (config.Value, bool) {
	s := stateOf(r)
	if s == nil || s.cfg == nil {
		return nil, false
	}
	return s.cfg.File(key)
}

// phpHeader gives a request header as PHP sees it in $_SERVER: the web
// server joins repeated headers with ", ".
func phpHeader(r *http.Request, name string) (string, bool) {
	v, ok := r.Header[http.CanonicalHeaderKey(name)]
	if !ok {
		return "", false
	}
	out := ""
	for i, s := range v {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out, true
}
