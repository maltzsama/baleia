package activities

import (
	"context"
	"time"

	"github.com/maltzsama/baleia/internal/resultstore"
	"go.temporal.io/sdk/activity"
)

// resultPurgeLimit is how many result objects one PurgeResults deletes, so a
// large backlog is worked through in bounded activities.
const resultPurgeLimit = 100_000

// resultPurger is what result retention needs of the result store.
type resultPurger interface {
	Purge(ctx context.Context, cutoff time.Time, limit int, progress func(resultstore.PurgeStats)) (resultstore.PurgeStats, error)
}

// SetResultRetention wires the retention of stored query results.
func (a *Activities) SetResultRetention(p resultPurger, retention time.Duration) {
	a.resultPurger, a.resultRetention = p, retention
}

// PurgeResultsParams is the input of PurgeResults.
type PurgeResultsParams struct {
	// StartedAt is when the pass began: the retention counts back from it, so
	// every activity of the pass uses the same cutoff.
	StartedAt time.Time
}

// PurgeResultsResult counts what one PurgeResults removed. It carries no key.
type PurgeResultsResult struct {
	Keys    int
	Objects int
	Bytes   int64
	Failed  int
	More    bool
}

// PurgeResults deletes the data keys and objects of results past their
// retention, up to resultPurgeLimit objects. Running it again is safe.
func PurgeResults(ctx context.Context, params PurgeResultsParams) (PurgeResultsResult, error) {
	return defaultActivities.purgeResults(ctx, params)
}

func (a *Activities) purgeResults(ctx context.Context, p PurgeResultsParams) (PurgeResultsResult, error) {
	if a.resultPurger == nil || a.resultRetention <= 0 || p.StartedAt.IsZero() {
		return PurgeResultsResult{}, nil
	}
	st, err := a.resultPurger.Purge(ctx, p.StartedAt.Add(-a.resultRetention), resultPurgeLimit,
		func(st resultstore.PurgeStats) { activity.RecordHeartbeat(ctx, st) })
	logger := activity.GetLogger(ctx)
	logger.Info("result retention: deleted expired results",
		"keys", st.Keys, "objects", st.Objects, "bytes", st.Bytes, "failed", st.Failed, "more", st.More)
	if st.DeleteError != nil {
		logger.Warn("result retention: objects could not be deleted", "failed", st.Failed, "err", st.DeleteError)
	}
	return PurgeResultsResult{Keys: st.Keys, Objects: st.Objects, Bytes: st.Bytes, Failed: st.Failed, More: st.More}, err
}
