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
// change shows at the next one; an unreadable store keeps the last value read,
// and exports nothing only before the first successful read (#1335).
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
	current = nil
	if got := scheduleIntervals(t, reg); got["lens-cluster-poller"] != 5 || got["lens-query-poller"] != 30 {
		t.Fatalf("unreadable store exported %v, want the last values read", got)
	}

	failure = nil
	current = map[string]time.Duration{"lens-cluster-poller": 60 * time.Second, "lens-query-poller": 30 * time.Second}
	if got := scheduleIntervals(t, reg); got["lens-cluster-poller"] != 60 {
		t.Fatalf("after recovery = %v, want the new interval", got)
	}
}

// TestWatchScheduleIntervals_NeverRead: before any successful read there is
// nothing to keep, so nothing is exported.
func TestWatchScheduleIntervals_NeverRead(t *testing.T) {
	t.Parallel()
	reg := New("worker")
	reg.WatchScheduleIntervals(nil, func(context.Context) (map[string]time.Duration, error) {
		return nil, errors.New("db down")
	})
	if got := scheduleIntervals(t, reg); len(got) != 0 {
		t.Fatalf("exported %v before any read, want nothing", got)
	}
}
