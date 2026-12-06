package monitoring

import (
	"github.com/maltzsama/baleia/internal/db"
)

// Rates are the per-second figures between two cluster samples (#1336). Trino
// reports the input rows, input bytes and CPU time as running totals, so a rate
// is the difference between two samples over the time between them. A figure is
// nil when either sample lacks the total (the REST fallback reports none) or
// when the total went down: the coordinator forgets old queries, and the
// difference is then not the work done in between.
type Rates struct {
	RowsPerSecond       *float64
	BytesPerSecond      *float64
	CPUSecondsPerSecond *float64
}

// RatesBetween computes the rates from prev to cur, which must be the later
// sample.
func RatesBetween(prev, cur db.ClusterSnapshot) Rates {
	seconds := cur.CapturedAt.Time.Sub(prev.CapturedAt.Time).Seconds()
	if !prev.CapturedAt.Valid || !cur.CapturedAt.Valid || seconds <= 0 {
		return Rates{}
	}
	return Rates{
		RowsPerSecond:       rate(prev.InputRowsTotal, cur.InputRowsTotal, seconds),
		BytesPerSecond:      rate(prev.InputBytesTotal, cur.InputBytesTotal, seconds),
		CPUSecondsPerSecond: rate(prev.CPUSecondsTotal, cur.CPUSecondsTotal, seconds),
	}
}

func rate[T int64 | float64](prev, cur *T, seconds float64) *float64 {
	if prev == nil || cur == nil || *cur < *prev {
		return nil
	}
	v := float64(*cur-*prev) / seconds
	return &v
}

// SeriesRates returns the rates of every point of a series against the one
// before it; the first point has none.
func SeriesRates(rows []db.ClusterSnapshot) []Rates {
	out := make([]Rates, len(rows))
	for i := 1; i < len(rows); i++ {
		out[i] = RatesBetween(rows[i-1], rows[i])
	}
	return out
}
