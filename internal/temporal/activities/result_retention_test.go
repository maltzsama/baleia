package activities

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/resultstore"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
)

type fakePurger struct {
	cutoff time.Time
	limit  int
	stats  resultstore.PurgeStats
	err    error
}

func (f *fakePurger) Purge(_ context.Context, cutoff time.Time, limit int, progress func(resultstore.PurgeStats)) (resultstore.PurgeStats, error) {
	f.cutoff, f.limit = cutoff, limit
	progress(f.stats)
	return f.stats, f.err
}

// TestPurgeResults: the cutoff is the retention before the pass started, the
// counts come back, and a delete failure is a count, not a retry.
func TestPurgeResults(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 5, 10, 3, 0, 0, 0, time.UTC)
	run := func(a *Activities, p PurgeResultsParams) (PurgeResultsResult, error) {
		var ts testsuite.WorkflowTestSuite
		env := ts.NewTestActivityEnvironment()
		env.RegisterActivity(a.purgeResults)
		var out PurgeResultsResult
		v, err := env.ExecuteActivity(a.purgeResults, p)
		if err == nil {
			err = v.Get(&out)
		}
		return out, err
	}

	f := &fakePurger{stats: resultstore.PurgeStats{Keys: 1, Objects: 2, Bytes: 3, Failed: 4, More: true, DeleteError: errors.New("denied")}}
	a := &Activities{}
	a.SetResultRetention(f, 7*24*time.Hour)
	out, err := run(a, PurgeResultsParams{StartedAt: started})
	require.NoError(t, err)
	require.Equal(t, PurgeResultsResult{Keys: 1, Objects: 2, Bytes: 3, Failed: 4, More: true}, out)
	require.Equal(t, started.Add(-7*24*time.Hour), f.cutoff)
	require.Equal(t, resultPurgeLimit, f.limit)

	f.err = errors.New("list failed")
	_, err = run(a, PurgeResultsParams{StartedAt: started})
	require.ErrorContains(t, err, "list failed")

	// Unwired, without a retention, or without a start to count back from,
	// nothing is deleted.
	called := &fakePurger{err: errors.New("called")}
	for _, unsafe := range []*Activities{{}, {resultPurger: called}} {
		_, err = run(unsafe, PurgeResultsParams{StartedAt: started})
		require.NoError(t, err)
	}
	f.err = errors.New("called")
	_, err = run(a, PurgeResultsParams{})
	require.NoError(t, err)
}
