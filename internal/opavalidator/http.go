package opavalidator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

// maxRequestBytes bounds one validation request: a catalog's Rego and its
// tests are text, well under this.
const maxRequestBytes = 2 << 20

// Handler serves POST /check, POST /test and POST /eval. It is an internal
// service: no authentication, and its Deployment keeps it out of the network
// egress path.
func writeError(w http.ResponseWriter, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		http.Error(w, err.Error(), http.StatusGatewayTimeout)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func Handler(timeout time.Duration) http.Handler {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	mux := http.NewServeMux()
	decode := func(w http.ResponseWriter, r *http.Request, into any) bool {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return false
		}
		body := http.MaxBytesReader(w, r.Body, maxRequestBytes)
		defer func() { _ = body.Close() }()
		if err := json.NewDecoder(body).Decode(into); err != nil {
			if err == io.EOF {
				http.Error(w, "a JSON body is required", http.StatusBadRequest)
				return false
			}
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return false
		}
		return true
	}
	write := func(w http.ResponseWriter, out any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(out); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}
	mux.HandleFunc("/check", func(w http.ResponseWriter, r *http.Request) {
		var req CheckRequest
		if !decode(w, r, &req) {
			return
		}
		resp, err := Check(r.Context(), req, timeout)
		if err != nil {
			writeError(w, err)
			return
		}
		write(w, resp)
	})
	mux.HandleFunc("/test", func(w http.ResponseWriter, r *http.Request) {
		var req TestRequest
		if !decode(w, r, &req) {
			return
		}
		resp, err := Test(r.Context(), req, timeout)
		if err != nil {
			writeError(w, err)
			return
		}
		write(w, resp)
	})
	mux.HandleFunc("/eval", func(w http.ResponseWriter, r *http.Request) {
		var req EvalRequest
		if !decode(w, r, &req) {
			return
		}
		resp, err := Eval(r.Context(), req, timeout)
		if err != nil {
			writeError(w, err)
			return
		}
		write(w, resp)
	})
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return mux
}
