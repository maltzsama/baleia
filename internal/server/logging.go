package server

import (
	"bufio"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/maltzsama/baleia/internal/auth"
)

// responseRecorder captures the status code and body size for logging.
type responseRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *responseRecorder) WriteHeader(code int) {
	// Informational responses (1xx) precede the final status; only the final
	// status is recorded. 101 Switching Protocols is a terminal status for an
	// upgrade (WebSocket), so it is recorded.
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		r.ResponseWriter.WriteHeader(code)
		return
	}
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// Hijack lets protocol upgrades (the execution WebSocket) reach the underlying
// connection. Without it the upgrade fails with "response does not implement
// http.Hijacker" because the logger wraps the ResponseWriter.
func (r *responseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response writer does not support hijacking")
	}
	return hijacker.Hijack()
}

// Flush lets streaming handlers (results, audit CSV) flush through the logger.
func (r *responseRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (r *responseRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// StructuredLogger emits one JSON log line per request with the fields operators
// filter on. It is deliberately conservative: it never logs request bodies,
// headers, query parameters, or credentials, so secrets cannot reach logs here.
func StructuredLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &responseRecorder{ResponseWriter: w}

			// Give handlers a place to record an actor resolved downstream (the
			// WebSocket token flow) for the request log.
			ctx := auth.WithLogActorHolder(r.Context())
			r = r.WithContext(ctx)

			// Deferred: a handler that cuts a response short panics, and the
			// request is logged all the same.
			defer func() {
				if rec.status == 0 {
					rec.status = http.StatusOK
				}

				attrs := []any{
					"request_id", middleware.GetReqID(r.Context()), //nolint:contextcheck // as the handler left it
					"method", r.Method,
					"route", routePattern(r),
					"status", rec.status,
					"duration_ms", time.Since(start).Milliseconds(),
					"bytes", rec.bytes,
				}
				actor := auth.LogActor(r.Context()) //nolint:contextcheck // as the handler left it
				if actor == "" {
					actor = auth.UserIDFromContext(r.Context()) //nolint:contextcheck // as the handler left it
				}
				if actor != "" {
					attrs = append(attrs, "actor_id", actor)
				}
				// The logger's handler adds trace_id and span_id from the context
				// (obs.NewLogger, #379).
				logger.InfoContext(ctx, "http_request", attrs...)
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// RequestIDHeader copies the chi request id into the X-Request-ID response
// header so callers can correlate a response with the server log line.
func RequestIDHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := middleware.GetReqID(r.Context()); id != "" {
			w.Header().Set("X-Request-ID", id)
		}
		next.ServeHTTP(w, r)
	})
}

// routePattern returns the matched chi route template (low cardinality) when
// available, otherwise the raw path. The query string is never included.
func routePattern(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if pattern := rc.RoutePattern(); pattern != "" {
			return pattern
		}
	}
	return r.URL.Path
}
