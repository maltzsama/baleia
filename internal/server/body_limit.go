package server

import (
	"net/http"
	"regexp"

	"github.com/maltzsama/baleia/internal/api"
)

// largeBodyRoutes are the operations whose request body is legitimately far
// bigger than a typical API call. Each gets the configured cap multiplied by
// its factor, so one setting (BALEIA_HTTP_MAX_BODY_BYTES) scales both
// (TestLargeBodyRoutesMatchSpec keeps the table equal to the free-form bodies
// of api/swagger.yaml).
var largeBodyRoutes = []largeBodyRoute{
	// A content-as-code bundle holds every query, metric and model of a space.
	{pattern: regexp.MustCompile(`^/api/v1/workspaces/[^/]+/spaces/[^/]+/import$`), factor: 8},
}

type largeBodyRoute struct {
	pattern *regexp.Regexp
	factor  int64
}

// bodyLimitFor is the request body cap of a path: the default, or the
// default times the factor of the large-body route it matches.
func bodyLimitFor(path string, limit int64) int64 {
	for _, route := range largeBodyRoutes {
		if route.pattern.MatchString(path) {
			return limit * route.factor
		}
	}
	return limit
}

// MaxRequestBody caps the size of a request body. A request that declares a
// length over the cap is answered at once; one that streams more than the cap
// fails its read, which the strict handlers map to the same answer
// (strictRequestError).
func MaxRequestBody(limit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			maxBytes := bodyLimitFor(r.URL.Path, limit)
			if r.ContentLength > maxBytes {
				writePayloadTooLarge(w)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			next.ServeHTTP(w, r)
		})
	}
}

func writePayloadTooLarge(w http.ResponseWriter) {
	// The connection is not reused: the unread body would be parsed as the
	// next request.
	w.Header().Set("Connection", "close")
	writeStrictError(w, http.StatusRequestEntityTooLarge, string(api.ErrorCodePayloadTooLarge), "request body too large")
}
