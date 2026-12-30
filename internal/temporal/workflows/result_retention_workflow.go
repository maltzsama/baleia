package workflows

import (
	"fmt"
	"time"

	"github.com/maltzsama/baleia/internal/temporal/activities"
	"github.com/maltzsama/baleia/internal/temporal/schedules"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// maxResultPurgeRounds bounds the activities of one pass, and so its history;
// what is left is for the next day's pass.
const maxResultPurgeRounds = 100

// ResultRetentionWorkflow deletes stored query results past their retention
// (schedule result-retention, daily). It does one pass over the backlog, in
// bounded activities, and returns.
func ResultRetentionWorkflow(ctx workflow.Context) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Hour,
		HeartbeatTimeout:    2 * time.Minute,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
	})
	params := activities.PurgeResultsParams{StartedAt: workflow.Now(ctx)}
	failed := 0
	for range maxResultPurgeRounds {
		var res activities.PurgeResultsResult
		if err := workflow.ExecuteActivity(ctx, activities.PurgeResults, params).Get(ctx, &res); err != nil {
			return err
		}
		// A round meets the objects that failed before it again.
		failed = max(failed, res.Failed)
		if !res.More || res.Objects == 0 {
			break
		}
	}
	if failed > 0 {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("%d expired result objects could not be deleted", failed), "result_purge_incomplete", nil)
	}
	return workflow.ExecuteActivity(ctx, activities.SchedulePassSucceeded,
		activities.SchedulePassSucceededParams{Schedule: schedules.ResultRetention}).Get(ctx, nil)
}
