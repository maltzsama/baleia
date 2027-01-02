// Package workerapp wires the Temporal worker: its activities, workflows,
// schedules and process listeners. The Trino client behind the Lens monitor is
// built by cmd/worker, the worker's wiring site (ADR 0007).
package workerapp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/maltzsama/baleia/internal/app"
	auditexport "github.com/maltzsama/baleia/internal/audit/export"
	"github.com/maltzsama/baleia/internal/bindings"
	"github.com/maltzsama/baleia/internal/bindings/stored"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/datapolicy/viewinspect"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/metadata"
	"github.com/maltzsama/baleia/internal/obs"
	"github.com/maltzsama/baleia/internal/opaclient"
	"github.com/maltzsama/baleia/internal/resultstore"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/temporal/activities"
	"github.com/maltzsama/baleia/internal/temporal/workflows"
	"github.com/maltzsama/baleia/internal/trino/monitor"
	"github.com/maltzsama/baleia/internal/webhooks"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
	"go.temporal.io/sdk/worker"
)

// TaskQueue is the Temporal task queue every Baleia workflow and activity
// shares.
const TaskQueue = "baleia-task-queue"

// New builds the worker, wires its activities and registers its workflows. The
// Lens monitor is injected because its Trino client belongs to the command's
// wiring site.
func New(core *app.Core, cfg *config.Config, logger *slog.Logger, lens *monitor.Monitor) (worker.Worker, *activities.Activities, error) {
	w := worker.New(core.Temporal, TaskQueue, worker.Options{
		Interceptors: obs.WorkerInterceptors(),
		// The default holds heartbeats back for 80% of the heartbeat timeout.
		MaxHeartbeatThrottleInterval: activities.HeartbeatInterval,
	})
	act, err := wireActivities(core, cfg, logger, lens)
	if err != nil {
		return nil, nil, err
	}
	activities.Register(w, act)
	registerWorkflows(w)
	return w, act, nil
}

// wireActivities builds and configures the worker's activities.
func wireActivities(core *app.Core, cfg *config.Config, logger *slog.Logger, lens *monitor.Monitor) (*activities.Activities, error) {
	reg := core.Metrics
	results := resultstore.New(resultstore.S3(core.Storage), core.StoreRepo, core.ResultKeyring)
	act := activities.New(logger, core.Notifier, core.StoreRepo, cfg, core.Keyring, core.Connections, core.Engines, nil, results, core.Dialects)
	act.SetLensMonitor(lens)
	act.SetStore(core.StoreRepo)
	act.SetDirectoryDialer(core.Dialer)
	act.SetMetrics(reg)
	act.SetTemporal(core.Temporal)
	// Stored results are read only under the data policies they were filtered
	// with (ADR 0028).
	act.SetResultPolicies(resultaccess.Policies{
		Enabled: cfg.DataPoliciesEnabled(), Revisions: repo.NewDataPolicies(core.Store), Engines: core.StoreRepo,
	})
	// Data policies (ADR 0028): the key is loaded only while they are on.
	if core.DataPolicySigningKey != nil {
		trusted := map[string]bool{}
		for _, name := range []string{cfg.TrinoAdminUser, cfg.TrinoServiceUser} {
			if name != "" {
				trusted[name] = true
			}
		}
		act.SetDataPolicyPublisher(&datapolicy.Publisher{
			Store: repo.NewDataPolicies(core.Store), Objects: core.Bundles, Key: core.DataPolicySigningKey,
			Lease: cfg.DataPolicyLease, IdentityMode: cfg.TrinoUserIdentity, Trusted: trusted,
			// A re-issue that expands a mask by tag onto a new table must judge
			// the SECURITY DEFINER views, as a publish does (ADR 0028, 0033).
			Views: func(ctx context.Context) (datapolicy.ViewInspection, error) {
				return viewinspect.Inspect(ctx, core.Queries, core.Connections, core.Keyring)
			},
		})
	}
	// Hosted Rego (ADR 0034): the OPA validator is its own service, called
	// from the worker; the worker never runs OPA itself.
	if cfg.DataPoliciesEnabled() {
		act.SetDataPolicyRegoStore(repo.NewDataPolicies(core.Store))
	}
	if cfg.OPAValidatorURL != "" {
		act.SetOPAValidator(opaclient.NewClient(cfg.OPAValidatorURL))
	}
	r := core.StoreRepo
	act.SetMetadataSyncer(metadata.NewSyncer(r, func(ctx context.Context, runID db.UUID, fn func(metadata.Store) error) error {
		return r.TxMetadata(ctx, runID, func(tx *repo.Repo) error { return fn(tx) })
	}, metadata.NewSources(r, core.Keyring, core.Connections, core.Engines, logger)))
	reg.WatchMetadataStaleness(logger, core.Queries.MaxMetadataStalenessSeconds)
	// Without a Trino there is no coordinator for the binder to talk to.
	if cfg.HasTrino() {
		wireBinder(act, core, cfg)
	}
	act.SetAudit(core.Audit)
	act.SetResultRetention(results, cfg.ResultRetentionWindow())
	if cfg.WebhooksEnabled && core.Realtime.Enabled() {
		act.SetWebhook(func(ctx context.Context, ev webhooks.Event) {
			_ = core.Outbox.Notify(ctx, "webhook", ev.Marshal())
		})
	}

	// Audit export to OpenSearch (#50): disabled unless a URL is configured.
	if cfg.AuditExportURL != "" {
		sink, err := auditexport.NewHTTPBulk(auditexport.Config{
			URL: cfg.AuditExportURL, Index: cfg.AuditExportIndex, Auth: cfg.AuditExportAuth,
			User: cfg.AuditExportUser, Password: cfg.AuditExportPassword, Token: cfg.AuditExportToken, CAFile: cfg.AuditExportCAFile,
		}, obs.WrapHTTPClient(&http.Client{Timeout: 60 * time.Second}))
		if err != nil {
			return nil, fmt.Errorf("audit export sink: %w", err)
		}
		pg := auditexport.Postgres{Queries: core.StoreRepo}
		// Registered once: calling AuditExport() per lag report would register
		// the collectors again and panic.
		exportMetrics := reg.AuditExport()
		act.SetAuditExporter(&auditexport.Exporter{
			Source: pg, Cursor: pg, Sink: sink,
			Stream: auditexport.StreamAudit,
			Index:  cfg.AuditExportIndex, Batch: cfg.AuditExportBatch, Lag: auditexport.DefaultSafetyLag,
			OnBatch: exportMetrics.Observe,
			OnLag:   func(t time.Time) { exportMetrics.SetLag(time.Since(t).Seconds()) },
		})
	}
	if err := wireColdRetention(act, core, cfg, logger); err != nil {
		return nil, err
	}
	return act, nil
}

// wireBinder wires the activities that go through core.Binder, which always
// talks to TRINO_URL's coordinator: catalog observation, binding
// reconciliation and the sweep of connection-test catalogs.
func wireBinder(act *activities.Activities, core *app.Core, cfg *config.Config) {
	// The dispatcher observes federated engines' catalogs (adopting the ones
	// Baleia did not create) with the binder, as the catalog DDL identity.
	binder := core.Binder
	act.SetEngineObserver(func(ctx context.Context, eng db.Engine, clusterID db.UUID) error {
		q := core.StoreRepo
		l := bindings.Lifecycle{Store: q, Binder: binder.WithStore(q), Engine: bindings.EngineRef{ID: eng.ID, ClusterID: clusterID}, ConnectionID: eng.ConnectionID}
		if _, err := l.Observe(ctx); err != nil {
			return err
		}
		_, err := q.DisableMissingAdoptedBindings(ctx, eng.ID)
		return err
	})
	// Binding reconciliation (#37): managed drift only; adopted catalogs are
	// reported, never changed.
	act.SetEphemeralSweeper(func(ctx context.Context) (int, error) { return binder.SweepEphemeral(ctx, core.Queries) })
	projector := stored.Projector{Store: core.Queries, Keyring: core.Keyring, Providers: core.Connections, Binder: binder}
	act.SetEngineReconciler(func(ctx context.Context, eng db.Engine, clusterID db.UUID, dryRun bool, onAction func(context.Context, bindings.Action)) (bindings.Report, error) {
		q := core.StoreRepo
		r := bindings.Reconciler{
			Lifecycle:  bindings.Lifecycle{Store: q, Binder: binder.WithStore(q), Engine: bindings.EngineRef{ID: eng.ID, ClusterID: clusterID}, ConnectionID: eng.ConnectionID},
			Store:      q,
			Project:    projector.Project,
			MaxActions: cfg.ReconcileMaxActions,
			OnAction:   onAction,
		}
		return r.Run(ctx, dryRun)
	})
}

// registerWorkflows registers every workflow the task queue runs.
func registerWorkflows(w worker.Worker) {
	w.RegisterWorkflow(workflows.QueryExecutionWorkflowV3)
	w.RegisterWorkflow(workflows.QueryExecutionWorkflowV4)
	w.RegisterWorkflow(workflows.AdmissionWorkflow)
	w.RegisterWorkflow(workflows.LensQueryPollWorkflow)
	w.RegisterWorkflow(workflows.LensClusterPollWorkflow)
	w.RegisterWorkflow(workflows.LensTableHealthWorkflow)
	w.RegisterWorkflow(workflows.LensMaintenanceWorkflow)
	w.RegisterWorkflow(workflows.MaintenanceRunWorkflow)
	w.RegisterWorkflow(workflows.MaintenanceOperationWorkflow)
	w.RegisterWorkflow(workflows.MaintenanceRoundWorkflow)
	w.RegisterWorkflow(workflows.TableHealthAnalyzeWorkflow)
	w.RegisterWorkflow(workflows.RetrieverDispatchWorkflow)
	w.RegisterWorkflow(workflows.RetrieverRefreshWorkflow)
	w.RegisterWorkflow(workflows.MetadataSyncWorkflow)
	w.RegisterWorkflow(workflows.MetadataSyncDispatchWorkflow)
	w.RegisterWorkflow(workflows.AuditPartitionsWorkflow)
	w.RegisterWorkflow(workflows.AuditExportWorkflow)
	w.RegisterWorkflow(workflows.AuditOffloadWorkflow)
	w.RegisterWorkflow(workflows.QueryHistoryOffloadWorkflow)
	w.RegisterWorkflow(workflows.AuditRetentionWorkflow)
	w.RegisterWorkflow(workflows.QueryHistoryRetentionWorkflow)
	w.RegisterWorkflow(workflows.CatalogReconcileWorkflow)
	w.RegisterWorkflow(workflows.DirectoryReconcileWorkflow)
	w.RegisterWorkflow(workflows.EphemeralCatalogSweepWorkflow)
	w.RegisterWorkflow(workflows.TokenCleanupWorkflow)
	w.RegisterWorkflow(workflows.ResultRetentionWorkflow)
	w.RegisterWorkflow(workflows.RefreshTablePopularityWorkflow)
	w.RegisterWorkflow(workflows.DataPolicyReissueWorkflow)
	w.RegisterWorkflow(workflows.DataPolicyRegoWorkflow)
}
