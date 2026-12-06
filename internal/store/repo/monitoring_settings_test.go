package repo

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestMonitoringSettingStore: nothing exists until the first lock, the row it
// creates has the defaults and was never saved, a save is the one row, and a
// failed section leaves the row as it was (#1335).
func TestMonitoringSettingStore(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	r := New(gdb)
	user := createAPIKeyUser(t, gdb, "monitoring-settings@example.test")
	by := PGUUID(string(user.ID))

	if _, err := r.GetMonitoringSetting(ctx); !errors.Is(err, db.ErrNoRows) {
		t.Fatalf("get before any lock = %v, want db.ErrNoRows", err)
	}

	err := r.LockMonitoringSetting(ctx, func(_ context.Context, cur model.MonitoringSetting, _ MonitoringSave) error {
		if cur.ClusterPollSeconds != 30 || cur.QueryPollSeconds != 30 || cur.UpdatedAt != nil || cur.UpdatedBy != nil {
			t.Errorf("first lock sees %+v, want the unsaved defaults", cur)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var got model.MonitoringSetting
	err = r.LockMonitoringSetting(ctx, func(_ context.Context, _ model.MonitoringSetting, save MonitoringSave) error {
		var serr error
		got, serr = save(15, 90, by)
		return serr
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.ClusterPollSeconds != 15 || got.QueryPollSeconds != 90 || got.UpdatedBy == nil || got.UpdatedAt == nil {
		t.Fatalf("save = %+v", got)
	}

	boom := errors.New("section failed")
	err = r.LockMonitoringSetting(ctx, func(_ context.Context, _ model.MonitoringSetting, save MonitoringSave) error {
		if _, serr := save(60, 5, db.UUID{}); serr != nil {
			return serr
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the section's error", err)
	}
	stored, err := r.GetMonitoringSetting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ClusterPollSeconds != 15 || stored.QueryPollSeconds != 90 {
		t.Fatalf("a failed section changed the row: %+v", stored)
	}
	var rows int64
	if err := gdb.Table("monitoring_settings").Count(&rows).Error; err != nil || rows != 1 {
		t.Fatalf("rows = %d, %v; want the single row", rows, err)
	}
}

// TestLockMonitoringSetting_Serializes: a second section waits for the first
// to finish, so a save and the worker's boot reconciliation cannot interleave.
func TestLockMonitoringSetting_Serializes(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	r := New(gdb)
	if err := r.LockMonitoringSetting(ctx, func(context.Context, model.MonitoringSetting, MonitoringSave) error { return nil }); err != nil {
		t.Fatal(err)
	}

	var inside atomic.Int32
	var overlapped atomic.Bool
	section := func(context.Context, model.MonitoringSetting, MonitoringSave) error {
		if inside.Add(1) > 1 {
			overlapped.Store(true)
		}
		time.Sleep(300 * time.Millisecond)
		inside.Add(-1)
		return nil
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- r.LockMonitoringSetting(ctx, section) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if overlapped.Load() {
		t.Fatal("two sections held the lock at once")
	}
}

// TestLockMonitoringSetting_SurvivesCancel: canceling the request must not end
// the transaction, or the lock would go while the section still restores the
// schedules.
func TestLockMonitoringSetting_SurvivesCancel(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	r := New(gdb)
	ctx, cancel := context.WithCancel(context.Background())

	err := r.LockMonitoringSetting(ctx, func(_ context.Context, _ model.MonitoringSetting, save MonitoringSave) error {
		cancel()
		_, serr := save(20, 40, db.UUID{})
		return serr
	})
	if err != nil {
		t.Fatalf("section after cancel = %v, want it to finish under the lock", err)
	}
	stored, err := r.GetMonitoringSetting(context.Background())
	if err != nil || stored.ClusterPollSeconds != 20 || stored.QueryPollSeconds != 40 {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}

// TestLockMonitoringSetting_SectionContext: the context fn receives carries the
// lock's deadline and ignores the request's cancellation, so work done on it
// cannot outlive the lock.
func TestLockMonitoringSetting_SectionContext(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	r := New(gdb)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := r.LockMonitoringSetting(ctx, func(section context.Context, _ model.MonitoringSetting, _ MonitoringSave) error {
		if section.Err() != nil {
			t.Errorf("section context ended with the request: %v", section.Err())
		}
		dl, ok := section.Deadline()
		if !ok || time.Until(dl) > monitoringLockTimeout {
			t.Errorf("section deadline = %v (set %v), want one within %s", dl, ok, monitoringLockTimeout)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
