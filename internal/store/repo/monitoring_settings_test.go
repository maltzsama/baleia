package repo

import (
	"context"
	"errors"
	"testing"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestMonitoringSettingStore: nothing is saved until the first write, a write
// is the one row, and a second write replaces it (#1335).
func TestMonitoringSettingStore(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	r := New(gdb)
	user := createAPIKeyUser(t, gdb, "monitoring-settings@example.test")
	by := PGUUID(string(user.ID))

	if _, err := r.GetMonitoringSetting(ctx); !errors.Is(err, db.ErrNoRows) {
		t.Fatalf("get before any write = %v, want db.ErrNoRows", err)
	}

	got, err := r.SetMonitoringSetting(ctx, 15, 90, by)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClusterPollSeconds != 15 || got.QueryPollSeconds != 90 || got.UpdatedBy == nil || got.UpdatedAt.IsZero() {
		t.Fatalf("first write = %+v", got)
	}

	got, err = r.SetMonitoringSetting(ctx, 60, 5, db.UUID{})
	if err != nil {
		t.Fatal(err)
	}
	if got.ClusterPollSeconds != 60 || got.QueryPollSeconds != 5 || got.UpdatedBy != nil {
		t.Fatalf("second write = %+v", got)
	}
	var rows int64
	if err := gdb.Table("monitoring_settings").Count(&rows).Error; err != nil || rows != 1 {
		t.Fatalf("rows = %d, %v; want the single row", rows, err)
	}
}
