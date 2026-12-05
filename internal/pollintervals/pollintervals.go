// Package pollintervals holds how often the two Lens pollers run (#1335): the
// bounds an operator may set, the stored value and the fallback to the
// default. It is a leaf so the API, the worker, the schedule specs and the
// activities share one definition.
package pollintervals

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
)

// Bounds of the Lens poll intervals an operator may set. The floor keeps a
// poller from hammering the coordinator; the ceiling keeps the cluster
// snapshot the adaptive admission gate reads from going stale.
const (
	Default = 30 * time.Second
	Floor   = 5 * time.Second
	Ceiling = 10 * time.Minute
)

// Intervals are the cadences of the two Lens pollers. A zero field means
// Default.
type Intervals struct {
	Cluster time.Duration
	Query   time.Duration
}

// Valid reports whether d is a whole number of seconds inside the bounds.
func Valid(d time.Duration) bool {
	return d >= Floor && d <= Ceiling && d%time.Second == 0
}

// Resolved replaces a zero interval with the default.
func (p Intervals) Resolved() Intervals {
	if p.Cluster <= 0 {
		p.Cluster = Default
	}
	if p.Query <= 0 {
		p.Query = Default
	}
	return p
}

// Of reads the stored seconds. A value outside the bounds, which only a
// hand-edited row can hold, falls back to the default rather than starting a
// schedule nobody asked for.
func Of(s model.MonitoringSetting) Intervals {
	pick := func(seconds int) time.Duration {
		d := time.Duration(seconds) * time.Second
		if !Valid(d) {
			return Default
		}
		return d
	}
	return Intervals{Cluster: pick(s.ClusterPollSeconds), Query: pick(s.QueryPollSeconds)}
}

// Reader is the store the poll intervals are saved in.
type Reader interface {
	GetMonitoringSetting(ctx context.Context) (model.MonitoringSetting, error)
}

// Load returns the saved intervals, or the defaults when nothing has been
// saved.
func Load(ctx context.Context, r Reader) (Intervals, error) {
	s, err := r.GetMonitoringSetting(ctx)
	if errors.Is(err, db.ErrNoRows) {
		return Intervals{}.Resolved(), nil
	}
	if err != nil {
		return Intervals{}, fmt.Errorf("load monitoring settings: %w", err)
	}
	return Of(s), nil
}
