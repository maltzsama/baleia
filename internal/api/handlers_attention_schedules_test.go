package api

import (
	"slices"
	"testing"

	"github.com/maltzsama/baleia/internal/temporal/schedules"
)

// TestExpectedSchedules_ResultRetention: without its schedule stored results are
// never deleted, so a missing or paused one is reported to the administrator.
func TestExpectedSchedules_ResultRetention(t *testing.T) {
	t.Parallel()
	if ids := (&core{}).expectedScheduleIDs(); !slices.Contains(ids, schedules.ResultRetention) {
		t.Errorf("expected schedules = %v", ids)
	}
}
