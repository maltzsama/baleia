package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/app"
	"github.com/maltzsama/baleia/internal/bootstrap"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/server"
	"github.com/maltzsama/baleia/internal/temporal/activities"
	"github.com/maltzsama/baleia/internal/testdb"
	"github.com/maltzsama/baleia/internal/workerapp"
	"go.temporal.io/api/workflowservice/v1"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"google.golang.org/grpc"
)

// logBuffer collects the log of every goroutine of both processes.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Split(strings.TrimSpace(b.buf.String()), "\n")
}

// temporalStub stands in for the Temporal frontend: the client only needs a
// server to dial, and nothing here starts a workflow.
func temporalStub(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	// Every method answers Unimplemented, which the SDK's dial accepts.
	workflowservice.RegisterWorkflowServiceServer(srv, &workflowservice.UnimplementedWorkflowServiceServer{})
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(srv.Stop)
	return l.Addr().String()
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func awaitReady(t *testing.T, url string) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never answered 200: %v", url, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestStartWithoutTrino is #1425: the API and the worker start on an empty
// database with an empty TRINO_URL, are ready, register no engine and log no
// Trino problem, at boot or in their periodic passes.
//
//nolint:paralleltest // t.Setenv and the default logger are process-wide.
func TestStartWithoutTrino(t *testing.T) {
	dsn := testdb.DSN(t)
	port := freePort(t)
	for key, value := range map[string]string{
		"TRINO_URL":                "",
		"DATABASE_URL":             dsn,
		"TEMPORAL_HOST":            temporalStub(t),
		"PORT":                     port,
		"JWT_SECRET":               strings.Repeat("s", config.MinJWTSecretLen),
		"BALEIA_DB_MAX_CONNS":      "4",
		"BALEIA_REDIS_URL":         "",
		"BALEIA_ENCRYPTION_KEY":    strings.Repeat("e", config.MinEncryptionKeyLen),
		"BALEIA_TRINO_PASSWORD":    "",
		"BALEIA_TRINO_CA_FILE":     "",
		"BALEIA_DATA_POLICIES":     "",
		"BALEIA_BI_GATEWAY_ADDR":   "",
		"BALEIA_TRACING_ENABLED":   "",
		"BALEIA_DEFAULT_ENGINE_ID": "",
	} {
		t.Setenv(key, value)
	}
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}

	log := &logBuffer{}
	logger := slog.New(slog.NewJSONHandler(log, nil))
	before := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(before) })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// The API, as cmd/api starts it on the migrated database.
	apiCore, err := app.New(ctx, cfg, app.Options{Service: "api", PoolSize: 4, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(apiCore.Close)
	state := bootstrap.APIState{Store: apiCore.Store, Keyring: apiCore.Keyring, TrinoCA: apiCore.TrinoCA, Connections: apiCore.Connections}
	if err := bootstrap.PrepareAPI(ctx, logger, cfg, state); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(ctx, apiCore)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- srv.Run(ctx) }()
	awaitReady(t, "http://127.0.0.1:"+port+"/readyz")

	// The worker, with cmd/worker's wiring.
	core, err := app.New(ctx, cfg, app.Options{Service: "worker", PoolSize: 4, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.Close)
	monitor := newLensMonitor(core, cfg)
	if monitor != nil {
		t.Error("the lens monitor was built without a Trino")
	}
	_, act, err := workerapp.New(core, cfg, logger, monitor)
	if err != nil {
		t.Fatal(err)
	}

	engines, err := core.StoreRepo.ListEngines(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(engines) != 0 {
		t.Errorf("registered engines = %+v, want none", engines)
	}

	var wts testsuite.WorkflowTestSuite
	wts.SetLogger(tlog.NewStructuredLogger(logger))
	env := wts.NewTestActivityEnvironment()
	for _, pass := range []struct {
		activity any
		args     []any
	}{
		{activities.LensPollTrinoQueries, []any{activities.LensPollTrinoQueriesParams{}}},
		{activities.LensPollTrinoCluster, []any{activities.LensPollTrinoClusterParams{}}},
		{activities.SweepEphemeralCatalogs, nil},
		{activities.RefreshEngineCatalogs, nil},
		{activities.ReconcileCatalogs, []any{activities.ReconcileCatalogsParams{DryRun: true}}},
		{activities.ListEnabledIcebergCatalogs, []any{activities.ListEnabledIcebergCatalogsParams{}}},
		{activities.RetrieverDispatch, []any{activities.RetrieverDispatchParams{}}},
	} {
		env.RegisterActivity(pass.activity)
		if _, err := env.ExecuteActivity(pass.activity, pass.args...); err != nil {
			t.Errorf("periodic pass: %v", err)
		}
	}
	act.ReconcileAtBoot(ctx)
	awaitReady(t, "http://127.0.0.1:"+port+"/readyz")

	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("api: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("api did not shut down")
	}

	removed := false
	for _, line := range log.lines() {
		var record struct{ Level, Msg string }
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		removed = removed || strings.HasPrefix(record.Msg, "default trino engine removed")
		if (record.Level == "WARN" || record.Level == "ERROR") && strings.Contains(strings.ToLower(line), "trino") {
			t.Errorf("logged a Trino problem: %s", line)
		}
	}
	// Also proves the log was captured: the migrations seed the engine.
	if !removed {
		t.Error("the seeded default engine was not reported as removed")
	}
}
