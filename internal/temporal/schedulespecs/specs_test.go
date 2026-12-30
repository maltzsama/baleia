package schedulespecs

import (
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/pollintervals"
	"github.com/maltzsama/baleia/internal/temporal/schedules"
)

func TestCore(t *testing.T) {
	t.Parallel()
	specs := Core(90*time.Second, pollintervals.Intervals{})
	if len(specs) != 11 {
		t.Fatalf("Core returned %d specs, want 11", len(specs))
	}
	seen := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if spec.ID == "" || spec.Workflow == nil || spec.Every <= 0 {
			t.Fatalf("invalid spec: %+v", spec)
		}
		if seen[spec.ID] {
			t.Fatalf("duplicate schedule id %q", spec.ID)
		}
		seen[spec.ID] = true
	}
	if !seen[schedules.ResultRetention] {
		t.Fatal("result retention schedule is missing")
	}
	if !seen[schedules.MetadataSync] {
		t.Fatal("metadata sync schedule is missing")
	}
	for _, spec := range specs {
		if spec.ID == schedules.MetadataSync && spec.Every != 90*time.Second {
			t.Fatalf("metadata sync every = %s, want 90s", spec.Every)
		}
	}
}

// TestCore_PollIntervals: each Lens poller runs on its own interval, and a
// zero interval is the default (#1335).
func TestCore_PollIntervals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		polls       pollintervals.Intervals
		wantCluster time.Duration
		wantQuery   time.Duration
	}{
		{"zero is the default", pollintervals.Intervals{}, pollintervals.Default, pollintervals.Default},
		{"independent intervals", pollintervals.Intervals{Cluster: 10 * time.Second, Query: 2 * time.Minute}, 10 * time.Second, 2 * time.Minute},
		{"one left at the default", pollintervals.Intervals{Cluster: time.Minute}, time.Minute, pollintervals.Default},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := map[string]time.Duration{}
			for _, spec := range Core(time.Minute, tt.polls) {
				got[spec.ID] = spec.Every
			}
			if got[schedules.LensClusterPoller] != tt.wantCluster {
				t.Errorf("cluster poller every = %s, want %s", got[schedules.LensClusterPoller], tt.wantCluster)
			}
			if got[schedules.LensQueryPoller] != tt.wantQuery {
				t.Errorf("query poller every = %s, want %s", got[schedules.LensQueryPoller], tt.wantQuery)
			}
		})
	}
}

func TestOptionalSchedules(t *testing.T) {
	t.Parallel()
	if got := CatalogReconcile(time.Hour); got.ID != schedules.CatalogReconcile || got.Every != time.Hour || got.Workflow == nil {
		t.Fatalf("CatalogReconcile = %+v", got)
	}
	if got := AuditExport(time.Minute); got.ID != schedules.AuditExport || got.Every != time.Minute || got.Workflow == nil {
		t.Fatalf("AuditExport = %+v", got)
	}
}
