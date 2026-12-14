package server

import (
	"net/http"
	"strings"
)

// securityHeaders sets the browser security headers on every response of the
// API listener. frameAncestors are the sources, already normalized by
// config.NormalizeFrameAncestors, that may embed the app in a frame; none,
// the default, forbids framing.
func securityHeaders(frameAncestors []string) func(http.Handler) http.Handler {
	frame := "'none'"
	if len(frameAncestors) > 0 {
		frame = strings.Join(frameAncestors, " ")
	}
	policy := "frame-ancestors " + frame
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			h.Set("Content-Security-Policy", policy)
			if len(frameAncestors) == 0 {
				// Older browsers know only this header; with an allow-list it
				// would contradict the policy, so it is left out.
				h.Set("X-Frame-Options", "DENY")
			}
			next.ServeHTTP(w, r)
		})
	}
}
