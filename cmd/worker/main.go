package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/app"
	"github.com/maltzsama/baleia/internal/command"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/pollintervals"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/temporal/schedules"
	"github.com/maltzsama/baleia/internal/trino"
	"github.com/maltzsama/baleia/internal/trino/monitor"
	"github.com/maltzsama/baleia/internal/webhooks"
	"github.com/maltzsama/baleia/internal/workerapp"
	"go.temporal.io/sdk/worker"
)

func main() {
	command.Main("worker", run)
}

// run returns instead of exiting so every deferred Close runs.
func run(ctx context.Context, cfg *config.Config, logger *slog.Logger) error {
	core, err := command.OpenCore(ctx, cfg, logger, app.Options{Service: "worker", PoolSize: 10, Logger: logger})
	if err != nil {
		return err
	}
	defer core.Close()

	// The poll intervals are read from the saved settings at every scrape, so
	// BaleiaScheduleStale judges the pollers by the cadence in force (#1335).
	core.Metrics.WatchScheduleIntervals(logger, func(ctx context.Context) (map[string]time.Duration, error) {
		polls, err := pollintervals.Load(ctx, core.StoreRepo)
		if err != nil {
			return nil, err
		}
		return map[string]time.Duration{
			schedules.LensClusterPoller: polls.Cluster,
			schedules.LensQueryPoller:   polls.Query,
		}, nil
	})

	stopMetrics := workerapp.ServeMetrics(ctx, logger, cfg.WorkerMetricsAddr, core.Metrics, cfg.MetricsToken)
	defer stopMetrics()

	w, act, err := workerapp.New(core, cfg, logger, newLensMonitor(core, cfg))
	if err != nil {
		return err
	}
	if cfg.WebhooksEnabled && core.Realtime.Enabled() {
		go workerapp.RelayWebhooks(ctx, logger, core.Outbox, core.Realtime)
		go webhooks.NewRelay(logger, core.Realtime, core.StoreRepo.Webhooks, core.Dialer.HTTPClient(15*time.Second), core.Keyring, uuid.NewString(), core.Metrics.Prometheus()).Run(ctx)
	}

	if cfg.SchedulesEnabled {
		// Read the saved intervals and ensure the schedules under the settings
		// row's lock, the one a settings save holds, so a save that lands
		// during boot is neither overwritten nor missed (#1335).
		err := core.StoreRepo.LockMonitoringSetting(ctx, func(section context.Context, cur model.MonitoringSetting, _ repo.MonitoringSave) error {
			return workerapp.EnsureSchedules(section, core.Temporal, cfg, pollintervals.Of(cur))
		})
		if err != nil {
			return err
		}
		logger.InfoContext(ctx, "temporal schedules ensured")
	}

	logger.InfoContext(ctx, "worker started", "queue", workerapp.TaskQueue, "schedules_enabled", cfg.SchedulesEnabled)
	go workerapp.ServeHealth(ctx, logger, cfg.WorkerHealthPort)

	// One dry reconcile at boot: drift shows up in the log (counts only).
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		act.ReconcileAtBoot(ctx)
	}()

	return w.Run(worker.InterruptCh())
}

// newLensMonitor builds the reader of the default Trino coordinator's runtime
// state, as the service identity; nil when no Trino is configured.
func newLensMonitor(core *app.Core, cfg *config.Config) *monitor.Monitor {
	if !cfg.HasTrino() {
		return nil
	}
	return monitor.New(trino.NewWithHTTPClient(cfg.TrinoURL, cfg.TrinoServiceUser, core.TrinoHTTP)).WithUI(core.TrinoUI)
}
