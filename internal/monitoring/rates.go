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

// ThinRates thins the rates of rows alongside Downsample(rows, limit): each kept
// point carries the time-weighted mean of the rates of the raw intervals it
// stands for, so activity between two kept samples is not lost and a reset
// interval (no rate) does not count. A figure is nil when none of its intervals
// had one.
func ThinRates(rows []db.ClusterSnapshot, rates []Rates, limit int) []Rates {
	if limit <= 0 || len(rows) <= limit {
		return rates
	}
	out := make([]Rates, 0, limit)
	start := 0
	for i := 1; i <= limit; i++ {
		end := i*len(rows)/limit - 1
		var rowsAcc, bytesAcc, cpuAcc weighted
		for j := start; j <= end; j++ {
			if j == 0 {
				continue
			}
			dt := rows[j].CapturedAt.Time.Sub(rows[j-1].CapturedAt.Time).Seconds()
			rowsAcc.add(rates[j].RowsPerSecond, dt)
			bytesAcc.add(rates[j].BytesPerSecond, dt)
			cpuAcc.add(rates[j].CPUSecondsPerSecond, dt)
		}
		out = append(out, Rates{RowsPerSecond: rowsAcc.mean(), BytesPerSecond: bytesAcc.mean(), CPUSecondsPerSecond: cpuAcc.mean()})
		start = end + 1
	}
	return out
}

type weighted struct{ sum, seconds float64 }

func (w *weighted) add(rate *float64, seconds float64) {
	if rate != nil && seconds > 0 {
		w.sum += *rate * seconds
		w.seconds += seconds
	}
}

func (w weighted) mean() *float64 {
	if w.seconds == 0 {
		return nil
	}
	v := w.sum / w.seconds
	return &v
}
