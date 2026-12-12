// Package httpx is the HTTP base of the Go backend. It copies the PHP
// middleware stack of app/middlewares (Trust, CatchException, HSTS, CORS)
// and the prod error page, and adds a request id, an access log and the
// X-Mautic-Backend header.
package httpx

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"mauticgo/internal/platform/config"
)

// Options configures New.
type Options struct {
	// Config gives the current config. It is called once per request, as
	// the config can reload. It may return nil (no local config).
	Config func() *config.Config
	// Logger is the base logger. Nil means slog.Default().
	Logger *slog.Logger
}

// New gives the HTTP handler: the full middleware stack, with the routes
// that build adds (build may be nil). It gives an http.Handler and not the
// router, so no caller can add a middleware after the chain is built. build
// may use the router only while New runs; it must not keep it.
//
// The order (outermost first) copies app/middlewares/MiddlewareBuilder.php,
// where the highest priority is innermost:
//
//	request context (Go only) -> recovery (Go only) -> Trust (0) ->
//	CatchException (100) -> HSTS (900) -> CORS (1000) -> routing check -> handler
//
// VersionCheck and the dev IpRestrict middleware do not apply to the Go
// backend.
func New(opt Options, build func(chi.Router)) http.Handler {
	log := opt.Logger
	if log == nil {
		log = slog.Default()
	}
	mux := chi.NewRouter()
	mux.Use(
		requestContext(log, opt.Config),
		recovery,
		trustMiddleware,
		catchException,
		hsts,
		cors,
		routingCheck,
	)
	if build != nil {
		build(mux)
	}
	// chi runs the middlewares for unknown routes too, so 404 and 405
	// responses also pass through the stack. A chi router with no routes
	// skips its middlewares; With builds the chain, so a backend with no
	// route (all modules off) still answers through the stack.
	mux.With()
	// Return only the ServeHTTP method, so callers cannot add routes or
	// middlewares to the router after setup.
	return http.HandlerFunc(mux.ServeHTTP)
}

// Server timeouts. Writes have no total limit, so that long downloads and
// streams work; handlers that need one use http.ResponseController.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 60 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownTimeout   = 30 * time.Second
	maxHeaderBytes    = 1 << 20
)

// Serve runs an HTTP server on addr until ctx is done, then shuts it down
// gracefully. It gives nil after a clean shutdown.
func Serve(ctx context.Context, addr string, h http.Handler, log *slog.Logger) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serveListener(ctx, ln, h, log)
}

func serveListener(ctx context.Context, ln net.Listener, h http.Handler, log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		BaseContext:       func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
	}

	errc := make(chan error, 1)
	go func() {
		log.Info("http server listening", "addr", ln.Addr().String())
		errc <- srv.Serve(ln)
	}()

	select {
	case err := <-errc:
		return err // Serve failed before shutdown
	case <-ctx.Done():
	}

	log.Info("http server shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shutErr := srv.Shutdown(sctx)
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	if shutErr != nil {
		_ = srv.Close()
		return shutErr
	}
	return nil
}
