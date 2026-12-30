// Package schedulespecs is the single list of recurring Temporal Schedules the
// worker ensures. It lives outside schedules to avoid an import cycle:
// workflows import schedules for their metric labels.
package schedulespecs

import (
	"time"

	"github.com/maltzsama/baleia/internal/pollintervals"
	"github.com/maltzsama/baleia/internal/temporal/schedules"
	"github.com/maltzsama/baleia/internal/temporal/workflows"
)

// ClusterPoller is the spec of the Lens cluster poller, so a settings change
// can update one poller without ensuring the whole list.
func ClusterPoller(every time.Duration) schedules.Spec {
	return schedules.Spec{ID: schedules.LensClusterPoller, Workflow: workflows.LensClusterPollWorkflow, Every: every}
}

// QueryPoller is the spec of the Lens query poller.
func QueryPoller(every time.Duration) schedules.Spec {
	return schedules.Spec{ID: schedules.LensQueryPoller, Workflow: workflows.LensQueryPollWorkflow, Every: every}
}

// Core returns the schedules every worker ensures at boot. metadataSyncEvery
// comes from configuration and polls from the stored monitoring settings.
func Core(metadataSyncEvery time.Duration, polls pollintervals.Intervals) []schedules.Spec {
	polls = polls.Resolved()
	return []schedules.Spec{
		QueryPoller(polls.Query),
		ClusterPoller(polls.Cluster),
		{ID: schedules.LensTableHealth, Workflow: workflows.LensTableHealthWorkflow, Every: time.Hour},
		{ID: schedules.RetrieverScheduler, Workflow: workflows.RetrieverDispatchWorkflow, Every: 60 * time.Second},
		{ID: schedules.MetadataSync, Workflow: workflows.MetadataSyncDispatchWorkflow, Every: metadataSyncEvery},
		{ID: schedules.AuditPartitions, Workflow: workflows.AuditPartitionsWorkflow, Every: 24 * time.Hour},
		{ID: schedules.EphemeralCatalogSweeper, Workflow: workflows.EphemeralCatalogSweepWorkflow, Every: time.Minute},
		{ID: schedules.TokenCleanup, Workflow: workflows.TokenCleanupWorkflow, Every: 24 * time.Hour},
		{ID: schedules.ResultRetention, Workflow: workflows.ResultRetentionWorkflow, Every: 24 * time.Hour},
		{ID: schedules.DirectoryReconcile, Workflow: workflows.DirectoryReconcileWorkflow, Every: 15 * time.Minute},
		{ID: schedules.TablePopularity, Workflow: workflows.RefreshTablePopularityWorkflow, Every: 5 * time.Minute},
	}
}

// DataPolicyReissue re-issues the published data policy revision when it is
// due (ADR 0028).
func DataPolicyReissue(every time.Duration) schedules.Spec {
	return schedules.Spec{ID: schedules.DataPolicyReissue, Workflow: workflows.DataPolicyReissueWorkflow, Every: every}
}

// CatalogReconcile is the opt-in binding reconciliation schedule (#37).
func CatalogReconcile(every time.Duration) schedules.Spec {
	return schedules.Spec{ID: schedules.CatalogReconcile, Workflow: workflows.CatalogReconcileWorkflow, Every: every}
}

// AuditExport is the audit export schedule (#50), enabled when a sink exists.
func AuditExport(every time.Duration) schedules.Spec {
	return schedules.Spec{ID: schedules.AuditExport, Workflow: workflows.AuditExportWorkflow, Every: every}
}

// AuditOffload is the audit S3 cold offload schedule, enabled when the audit
// cold bucket is configured (ADR 0024).
func AuditOffload(every time.Duration) schedules.Spec {
	return schedules.Spec{ID: schedules.AuditOffload, Workflow: workflows.AuditOffloadWorkflow, Every: every}
}

// QueryHistoryOffload is the query-history S3 cold offload schedule, enabled
// when the query-history cold bucket is configured (ADR 0024).
func QueryHistoryOffload(every time.Duration) schedules.Spec {
	return schedules.Spec{ID: schedules.QueryHistoryOffload, Workflow: workflows.QueryHistoryOffloadWorkflow, Every: every}
}

// AuditRetention is the audit-trail retention schedule (ADR 0024). It runs on
// the stream's cadence, a five-field cron expression in UTC (ADR 0026).
func AuditRetention(cron string) schedules.Spec {
	return schedules.Spec{ID: schedules.AuditRetention, Workflow: workflows.AuditRetentionWorkflow, Cron: cron}
}

// QueryHistoryRetention is the query-history retention schedule (ADR 0024),
// on its stream's cadence.
func QueryHistoryRetention(cron string) schedules.Spec {
	return schedules.Spec{ID: schedules.QueryHistoryRetention, Workflow: workflows.QueryHistoryRetentionWorkflow, Cron: cron}
}
