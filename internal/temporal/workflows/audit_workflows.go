package workflows

import (
	"time"

	"github.com/maltzsama/baleia/internal/temporal/activities"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// AuditPartitionsWorkflow keeps the audit trail's daily partitions ahead
// of time (schedule audit-partitions, daily, #45, ADR 0026). A missing partition makes
// every audit write fail, so a day of retries is cheap insurance.
func AuditPartitionsWorkflow(ctx workflow.Context) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
	})
	return workflow.ExecuteActivity(ctx, activities.EnsureAuditPartitions).Get(ctx, nil)
}

// AuditExportWorkflow runs one pass of the audit export to OpenSearch (#50):
// it loops batches until caught up (the activity bounds each pass), so the
// schedule never overlaps. A failure leaves the cursor in place (no data loss).
func AuditExportWorkflow(ctx workflow.Context) (int, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 6 * time.Minute,
		HeartbeatTimeout:    2 * time.Minute,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
	})
	var n int
	err := workflow.ExecuteActivity(ctx, activities.ExportAuditEvents).Get(ctx, &n)
	return n, err
}

// AuditOffloadWorkflow runs one pass of the audit S3 cold offload (ADR 0024):
// it finalizes a month with its manifest before the cursor advances past it.
func AuditOffloadWorkflow(ctx workflow.Context) (int, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 6 * time.Minute,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
	})
	var n int
	err := workflow.ExecuteActivity(ctx, activities.OffloadAudit).Get(ctx, &n)
	return n, err
}

// QueryHistoryOffloadWorkflow runs one pass of the query-history S3 cold
// offload (ADR 0024): executions and their statements are written as one
// month's pair before the cursor advances.
func QueryHistoryOffloadWorkflow(ctx workflow.Context) (int, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 6 * time.Minute,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
	})
	var n int
	err := workflow.ExecuteActivity(ctx, activities.OffloadQueryHistory).Get(ctx, &n)
	return n, err
}

// retentionTimeout bounds one retention pass. Gating a partition that spans a
// month reads every object of each of its days (ADR 0037).
const retentionTimeout = 10 * time.Minute

// AuditRetentionWorkflow drops the audit trail's past-hot-window partitions.
func AuditRetentionWorkflow(ctx workflow.Context) (int, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: retentionTimeout,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
	})
	var n int
	err := workflow.ExecuteActivity(ctx, activities.RetainAudit).Get(ctx, &n)
	return n, err
}

// QueryHistoryRetentionWorkflow drops the query-history past-hot-window
// partitions, executions and statements as a pair.
func QueryHistoryRetentionWorkflow(ctx workflow.Context) (int, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: retentionTimeout,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
	})
	var n int
	err := workflow.ExecuteActivity(ctx, activities.RetainQueryHistory).Get(ctx, &n)
	return n, err
}
