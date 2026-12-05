package activities

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/metrics"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/temporal/schedules"
)

// pollStore is a store holding the saved poll intervals.
type pollStore struct {
	db.Querier
	row model.MonitoringSetting
	err error
}

func (p pollStore) GetMonitoringSetting(context.Context) (model.MonitoringSetting, error) {
	return p.row, p.err
}

// gaugeValue reads one labelled gauge from the registry; ok is false when the
// series does not exist.
func gaugeValue(t *testing.T, reg *metrics.Registry, name, schedule string) (v float64, ok bool) {
	t.Helper()
	families, err := reg.Prometheus().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "schedule" && l.GetValue() == schedule {
					return m.GetGauge().GetValue(), true
				}
			}
		}
	}
	return 0, false
}

// TestPollPassDone: a successful pass of a Lens poller exports the interval
// in force, read from the saved settings on that pass, so the stale-schedule
// alert follows a change made through the API without a worker restart (#1335).
func TestPollPassDone(t *testing.T) {
	t.Parallel()
	saved := model.MonitoringSetting{ClusterPollSeconds: 120, QueryPollSeconds: 15}
	tests := []struct {
		name         string
		schedule     string
		store        pollStore
		passErr      error
		wantInterval float64 // 0 means the series must be absent
		wantSuccess  bool
	}{
		{name: "cluster poller exports the cluster interval", schedule: schedules.LensClusterPoller, store: pollStore{row: saved}, wantInterval: 120, wantSuccess: true},
		{name: "query poller exports the query interval", schedule: schedules.LensQueryPoller, store: pollStore{row: saved}, wantInterval: 15, wantSuccess: true},
		{name: "nothing saved exports the default", schedule: schedules.LensClusterPoller, store: pollStore{err: db.ErrNoRows}, wantInterval: 30, wantSuccess: true},
		{name: "a failed pass records nothing", schedule: schedules.LensClusterPoller, store: pollStore{row: saved}, passErr: errors.New("trino down")},
		{name: "an unreadable setting still records the pass", schedule: schedules.LensClusterPoller, store: pollStore{err: errors.New("db down")}, wantSuccess: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reg := metrics.New("worker")
			a := &Activities{store: tt.store, logger: slog.New(slog.DiscardHandler)}
			a.SetMetrics(reg)
			a.pollPassDone(context.Background(), tt.schedule, tt.passErr)

			got, ok := gaugeValue(t, reg, "baleia_schedule_interval_seconds", tt.schedule)
			if tt.wantInterval == 0 && ok {
				t.Errorf("interval = %v, want no series", got)
			}
			if tt.wantInterval != 0 && (!ok || got != tt.wantInterval) {
				t.Errorf("interval = %v (present %v), want %v", got, ok, tt.wantInterval)
			}
			if _, ok := gaugeValue(t, reg, "baleia_schedule_last_success_timestamp_seconds", tt.schedule); ok != tt.wantSuccess {
				t.Errorf("last success recorded = %v, want %v", ok, tt.wantSuccess)
			}
		})
	}
}
