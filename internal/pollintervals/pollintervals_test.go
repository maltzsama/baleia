package pollintervals

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
)

func TestValid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   time.Duration
		want bool
	}{
		{"floor", Floor, true},
		{"below the floor", Floor - time.Second, false},
		{"default", Default, true},
		{"ceiling", Ceiling, true},
		{"above the ceiling", Ceiling + time.Second, false},
		{"zero", 0, false},
		{"negative", -time.Second, false},
		{"sub-second part", 10*time.Second + time.Millisecond, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Valid(tt.in); got != tt.want {
				t.Errorf("Valid(%s) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// TestOf: a stored value outside the bounds, which only a
// hand-edited row can hold, falls back to the default.
func TestOf(t *testing.T) {
	t.Parallel()
	got := Of(model.MonitoringSetting{ClusterPollSeconds: 45, QueryPollSeconds: 1})
	if got.Cluster != 45*time.Second || got.Query != Default {
		t.Fatalf("Of = %+v", got)
	}
}

type fakePollStore struct {
	row model.MonitoringSetting
	err error
}

func (f fakePollStore) GetMonitoringSetting(context.Context) (model.MonitoringSetting, error) {
	return f.row, f.err
}

func TestLoad(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	tests := []struct {
		name    string
		store   fakePollStore
		want    Intervals
		wantErr error
	}{
		{"nothing saved is the default", fakePollStore{err: db.ErrNoRows}, Intervals{Cluster: Default, Query: Default}, nil},
		{"saved values", fakePollStore{row: model.MonitoringSetting{ClusterPollSeconds: 15, QueryPollSeconds: 60}}, Intervals{Cluster: 15 * time.Second, Query: time.Minute}, nil},
		{"a store failure is an error, not the default", fakePollStore{err: boom}, Intervals{}, boom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := Load(context.Background(), tt.store)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
