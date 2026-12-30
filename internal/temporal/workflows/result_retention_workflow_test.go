package workflows

import (
	"context"
	"errors"
	"testing"

	"github.com/maltzsama/baleia/internal/temporal/activities"
	"github.com/maltzsama/baleia/internal/temporal/schedules"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
)

// TestResultRetention_WorksThroughABacklog: rounds run while objects are left,
// all with the same start, and the pass counts only when nothing failed.
func TestResultRetention_WorksThroughABacklog(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		rounds    []activities.PurgeResultsResult
		succeeded bool
	}{
		"nothing expired":       {rounds: []activities.PurgeResultsResult{{}}, succeeded: true},
		"backlog":               {rounds: []activities.PurgeResultsResult{{Objects: 5, More: true}, {Objects: 5, More: true}, {Objects: 1}}, succeeded: true},
		"some objects failed":   {rounds: []activities.PurgeResultsResult{{Objects: 5, Failed: 1, More: true}, {Objects: 2}}},
		"nothing could be done": {rounds: []activities.PurgeResultsResult{{Failed: 9, More: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var ts testsuite.WorkflowTestSuite
			env := ts.NewTestWorkflowEnvironment()
			var starts []activities.PurgeResultsParams
			calls := 0
			env.OnActivity(activities.PurgeResults, mock.Anything, mock.Anything).Return(
				func(_ context.Context, p activities.PurgeResultsParams) (activities.PurgeResultsResult, error) {
					starts = append(starts, p)
					r := tc.rounds[calls]
					calls++
					return r, nil
				})
			if tc.succeeded {
				env.OnActivity(activities.SchedulePassSucceeded, mock.Anything,
					activities.SchedulePassSucceededParams{Schedule: schedules.ResultRetention}).Return(nil).Once()
			}

			env.ExecuteWorkflow(ResultRetentionWorkflow)

			require.True(t, env.IsWorkflowCompleted())
			if tc.succeeded {
				require.NoError(t, env.GetWorkflowError())
			} else {
				require.Error(t, env.GetWorkflowError())
			}
			env.AssertExpectations(t)
			require.Len(t, starts, len(tc.rounds))
			for _, p := range starts {
				require.False(t, p.StartedAt.IsZero())
				require.Equal(t, starts[0], p)
			}
		})
	}
}

func TestResultRetention_ActivityError(t *testing.T) {
	t.Parallel()
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()
	env.OnActivity(activities.PurgeResults, mock.Anything, mock.Anything).
		Return(activities.PurgeResultsResult{}, errors.New("database down"))

	env.ExecuteWorkflow(ResultRetentionWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.Error(t, env.GetWorkflowError())
}
