package metrics

import (
	"context"
	"errors"
	"testing"
	"time"
)

func scheduleIntervals(t *testing.T, reg *Registry) map[string]float64 {
	t.Helper()
	families, err := reg.Prometheus().Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, f := range families {
		if f.GetName() != "baleia_schedule_interval_seconds" {
			continue
		}
		for _, m := range f.GetMetric() {
			out[m.GetLabel()[0].GetValue()] = m.GetGauge().GetValue()
		}
	}
	return out
}

// TestWatchScheduleIntervals: the intervals are read at every scrape, so a
// change shows at the next one, and an unreadable store exports nothing
// instead of a stale value (#1335).
func TestWatchScheduleIntervals(t *testing.T) {
	t.Parallel()
	reg := New("worker")
	current := map[string]time.Duration{"lens-cluster-poller": 600 * time.Second, "lens-query-poller": 30 * time.Second}
	var failure error
	reg.WatchScheduleIntervals(nil, func(context.Context) (map[string]time.Duration, error) {
		return current, failure
	})

	got := scheduleIntervals(t, reg)
	if got["lens-cluster-poller"] != 600 || got["lens-query-poller"] != 30 {
		t.Fatalf("first scrape = %v", got)
	}

	current = map[string]time.Duration{"lens-cluster-poller": 5 * time.Second, "lens-query-poller": 30 * time.Second}
	if got := scheduleIntervals(t, reg); got["lens-cluster-poller"] != 5 {
		t.Fatalf("after the change = %v, want the new interval", got)
	}

	failure = errors.New("db down")
	if got := scheduleIntervals(t, reg); len(got) != 0 {
		t.Fatalf("unreadable store exported %v, want nothing", got)
	}
}
