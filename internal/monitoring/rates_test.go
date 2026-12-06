package monitoring

import (
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/db"
)

func sample(at time.Time, rows *int64, cpu *float64) db.ClusterSnapshot {
	return db.ClusterSnapshot{
		CapturedAt:     db.Timestamptz{Time: at, Valid: true},
		InputRowsTotal: rows, CPUSecondsTotal: cpu,
	}
}

func TestRatesBetween(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	i64 := func(v int64) *int64 { return &v }
	f64 := func(v float64) *float64 { return &v }
	tests := []struct {
		name      string
		prev, cur db.ClusterSnapshot
		rows, cpu *float64
	}{
		{"cumulative totals become rates", sample(t0, i64(100), f64(10)), sample(t0.Add(10*time.Second), i64(300), f64(15)), f64(20), f64(0.5)},
		{"a total that went down has no rate", sample(t0, i64(300), f64(15)), sample(t0.Add(10*time.Second), i64(100), f64(2)), nil, nil},
		{"the REST fallback reports no totals", sample(t0, nil, nil), sample(t0.Add(10*time.Second), i64(100), f64(2)), nil, nil},
		{"the same instant has no rate", sample(t0, i64(1), f64(1)), sample(t0, i64(5), f64(5)), nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := RatesBetween(tt.prev, tt.cur)
			eq := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
			if !eq(got.RowsPerSecond, tt.rows) || !eq(got.CPUSecondsPerSecond, tt.cpu) {
				t.Fatalf("rates = %+v %+v, want rows %v cpu %v", got.RowsPerSecond, got.CPUSecondsPerSecond, tt.rows, tt.cpu)
			}
		})
	}
}

func TestSeriesRates_FirstPointHasNone(t *testing.T) {
	t.Parallel()
	t0 := time.Now()
	v := int64(1)
	got := SeriesRates([]db.ClusterSnapshot{sample(t0, &v, nil), sample(t0.Add(time.Second), &v, nil)})
	if got[0].RowsPerSecond != nil || got[1].RowsPerSecond == nil {
		t.Fatalf("rates = %+v", got)
	}
}
