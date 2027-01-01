// Command opa-validator is Baleia's OPA service (ADR 0034): it wraps the OPA Go
// library and serves check, test and eval over HTTP. It is deployed as its own
// service, separate from the API and the worker.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/maltzsama/baleia/internal/opavalidator"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	addr := os.Getenv("BALEIA_OPA_VALIDATOR_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	timeout := opavalidator.DefaultTimeout
	if raw := os.Getenv("BALEIA_OPA_VALIDATOR_TIMEOUT"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			logger.Error("invalid BALEIA_OPA_VALIDATOR_TIMEOUT", "value", raw)
			os.Exit(1)
		}
		timeout = d
	}
	server := &http.Server{
		Addr:              addr,
		Handler:           opavalidator.Handler(timeout),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       timeout + 5*time.Second,
		WriteTimeout:      timeout + 5*time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() { errCh <- server.ListenAndServe() }()
	logger.Info("opa-validator listening", "addr", addr, "timeout", timeout.String())
	select {
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			logger.Warn("opa-validator shutdown", "err", err)
		}
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("opa-validator failed", "err", err)
			os.Exit(1)
		}
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("opa-validator failed", "err", err)
			os.Exit(1)
		}
	}
}
