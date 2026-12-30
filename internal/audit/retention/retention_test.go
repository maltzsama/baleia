package retention

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/persistence/partitioning"
)

type fakePartitions struct {
	parts   []partitioning.Partition
	dropped [][]time.Time
}

func (f *fakePartitions) ListPartitions(context.Context, string) ([]partitioning.Partition, error) {
	return f.parts, nil
}

func (f *fakePartitions) DropPartition(_ context.Context, _ string, from, until time.Time) error {
	f.dropped = append(f.dropped, []time.Time{from, until})
	return nil
}

type fakeCursor struct {
	at time.Time
}

func (f *fakeCursor) OccurredAt(context.Context, string, string) (time.Time, error) { return f.at, nil }

// fakeManifest is a manifest check: a day in have verifies, a day in invalid
// fails with its reason, and any other day has no manifest.
type fakeManifest struct {
	have    map[time.Time]bool
	invalid map[time.Time]string
	err     error
}

func (f *fakeManifest) Verify(_ context.Context, day time.Time) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if reason, ok := f.invalid[day]; ok {
		return reason, nil
	}
	if !f.have[day] {
		return "manifest missing", nil
	}
	return "", nil
}

// sealed marks every day of the months starting at each of from as verifying.
func sealed(from ...time.Time) map[time.Time]bool {
	have := map[time.Time]bool{}
	for _, m := range from {
		for d := m; d.Before(m.AddDate(0, 1, 0)); d = d.AddDate(0, 0, 1) {
			have[d] = true
		}
	}
	return have
}

func month(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func TestRetainGates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)

	// Partitions: Jan (old, cursor+manifest ok), Feb (old, manifest missing),
	// Mar (old, cursor behind), Oct (hot, not a candidate).
	jan := month(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	feb := month(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	mar := month(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	oct := month(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC))

	parts := &fakePartitions{parts: []partitioning.Partition{
		{Name: "audit_events_202601", From: jan, Until: jan.AddDate(0, 1, 0)},
		{Name: "audit_events_202602", From: feb, Until: feb.AddDate(0, 1, 0)},
		{Name: "audit_events_202603", From: mar, Until: mar.AddDate(0, 1, 0)},
		{Name: "audit_events_202610", From: oct, Until: oct.AddDate(0, 1, 0)},
	}}
	cursor := &fakeCursor{at: feb.AddDate(0, 1, 0)} // advanced past Feb, not Mar
	manifests := &fakeManifest{have: sealed(jan, mar)}

	var skipped []string
	r := &Retain{
		Table: "audit_events", Stream: "audit", SinkName: "s3",
		Partitions: parts, Cursor: cursor, Manifest: manifests,
		Retention: 30 * 24 * time.Hour, Grace: 7 * 24 * time.Hour,
		MaxPartitions: 62, // days: more than January alone
		Now:           func() time.Time { return now },
		OnSkip:        func(p, reason string) { skipped = append(skipped, p+":"+reason) },
	}
	dropped, err := r.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(dropped) != 1 || dropped[0] != "audit_events_202601" {
		t.Fatalf("dropped = %v, want [audit_events_202601]", dropped)
	}
	// Feb skipped (manifest missing), Mar skipped (cursor behind), Oct not a
	// candidate.
	if len(skipped) != 2 {
		t.Fatalf("skipped = %v", skipped)
	}
	for _, s := range skipped {
		if s == "audit_events_202602:2026-02-01: manifest missing" || s == "audit_events_202603:cursor not advanced" {
			continue
		}
		t.Fatalf("unexpected skip %q", s)
	}
}

func TestRetainMaxPartitions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	jan := month(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	feb := month(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))

	parts := &fakePartitions{parts: []partitioning.Partition{
		{Name: "audit_events_202601", From: jan, Until: jan.AddDate(0, 1, 0)},
		{Name: "audit_events_202602", From: feb, Until: feb.AddDate(0, 1, 0)},
	}}
	cursor := &fakeCursor{at: now}
	manifests := &fakeManifest{have: sealed(jan, feb)}

	r := &Retain{
		Table: "audit_events", Stream: "audit", SinkName: "s3",
		Partitions: parts, Cursor: cursor, Manifest: manifests,
		Retention: 30 * 24 * time.Hour, Grace: 7 * 24 * time.Hour,
		MaxPartitions: 1,
		Now:           func() time.Time { return now },
	}
	dropped, err := r.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(dropped) != 1 || dropped[0] != "audit_events_202601" {
		t.Fatalf("dropped = %v, want exactly one (the cap)", dropped)
	}
}

// TestRetainDryRun: a dry run reports the droppable partitions but never drops
// one (the manual `audit-prune --dry-run`).
func TestRetainDryRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	jan := month(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	parts := &fakePartitions{parts: []partitioning.Partition{
		{Name: "audit_events_202601", From: jan, Until: jan.AddDate(0, 1, 0)},
	}}
	r := &Retain{
		Table: "audit_events", Stream: "audit", SinkName: "s3",
		Partitions: parts, Cursor: &fakeCursor{at: now}, Manifest: &fakeManifest{have: sealed(jan)},
		Retention: 30 * 24 * time.Hour, MaxPartitions: -1, DryRun: true,
		Now: func() time.Time { return now },
	}
	names, err := r.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(names) != 1 || names[0] != "audit_events_202601" {
		t.Fatalf("names = %v, want the droppable partition", names)
	}
	if len(parts.dropped) != 0 {
		t.Fatalf("a dry run dropped %v", parts.dropped)
	}
}

// TestRetainCutoff: an explicit cutoff replaces now - retention - grace, so the
// manual `-before` month drives which partitions are candidates.
func TestRetainCutoff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	jan := month(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	parts := &fakePartitions{parts: []partitioning.Partition{
		{Name: "audit_events_202601", From: jan, Until: jan.AddDate(0, 1, 0)},
	}}
	// A 400-day hot window keeps January; the explicit cutoff makes it eligible.
	r := &Retain{
		Table: "audit_events", Stream: "audit", SinkName: "s3",
		Partitions: parts, Cursor: &fakeCursor{at: now}, Manifest: &fakeManifest{have: sealed(jan)},
		Retention: 400 * 24 * time.Hour, Grace: 7 * 24 * time.Hour,
		Cutoff:        month(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)),
		MaxPartitions: -1,
		Now:           func() time.Time { return now },
	}
	names, err := r.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(names) != 1 || names[0] != "audit_events_202601" {
		t.Fatalf("names = %v, want January dropped by the explicit cutoff", names)
	}
}

// TestRetainPreDrop: the PreDrop hook runs after the gates pass, with the
// partition's bounds, and before the partition is dropped.
func TestRetainPreDrop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	jan := month(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	parts := &fakePartitions{parts: []partitioning.Partition{
		{Name: "query_statements_202601", From: jan, Until: jan.AddDate(0, 1, 0)},
	}}
	var preFrom, preUntil time.Time
	r := &Retain{
		Table: "query_statements", Stream: "query_history", SinkName: "s3",
		Partitions: parts, Cursor: &fakeCursor{at: now}, Manifest: &fakeManifest{have: sealed(jan)},
		Retention: 30 * 24 * time.Hour, MaxPartitions: -1,
		PreDrop: func(_ context.Context, from, until time.Time) error {
			preFrom, preUntil = from, until
			return nil
		},
		Now: func() time.Time { return now },
	}
	names, err := r.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(names) != 1 {
		t.Fatalf("names = %v, want one", names)
	}
	if !preFrom.Equal(jan) || !preUntil.Equal(jan.AddDate(0, 1, 0)) {
		t.Fatalf("PreDrop got [%v, %v), want [%v, %v)", preFrom, preUntil, jan, jan.AddDate(0, 1, 0))
	}
}

// TestRetainDailyGates covers the daily layout: a day is droppable once it is
// past retention and grace, behind a cursor that has passed it and a manifest
// that validates; the cap counts days, and a manifest that fails validation
// holds only its own day.
func TestRetainDailyGates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC)
	day := func(d int) time.Time { return time.Date(2026, 9, d, 0, 0, 0, 0, time.UTC) }
	var all []partitioning.Partition
	have := map[time.Time]bool{}
	for d := 1; d <= 20; d++ { // Sep 1..20; the 45d+1d cutoff is Sep 30 03:00
		p := partitioning.Partition{Name: partitioning.PartitionName("audit_events", partitioning.Daily, day(d)), From: day(d), Until: day(d).AddDate(0, 0, 1)}
		all = append(all, p)
		have[day(d)] = true
	}
	// Today's partition and the horizon are never candidates.
	today := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	all = append(all, partitioning.Partition{Name: "audit_events_20261115", From: today, Until: today.AddDate(0, 0, 1)})
	have[today] = true

	newRetain := func(parts *fakePartitions, manifests *fakeManifest, cursor time.Time, limit int) (*Retain, *[]string) {
		skipped := &[]string{}
		return &Retain{
			Table: "audit_events", Stream: "audit", SinkName: "s3",
			Partitions: parts, Cursor: &fakeCursor{at: cursor}, Manifest: manifests,
			Retention: 45 * 24 * time.Hour, Grace: 24 * time.Hour,
			MaxPartitions: limit,
			Now:           func() time.Time { return now },
			OnSkip:        func(p, reason string) { *skipped = append(*skipped, p+":"+reason) },
		}, skipped
	}

	t.Run("cap counts days", func(t *testing.T) {
		t.Parallel()
		parts := &fakePartitions{parts: all}
		r, skipped := newRetain(parts, &fakeManifest{have: have}, now, 14)
		dropped, err := r.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Sep 1..20 all ended before Sep 30 03:00? Only Sep 1..29 would; the
		// twenty days here are all eligible, so the cap of 14 stops the run.
		if len(dropped) != 14 || dropped[0] != "audit_events_20260901" || dropped[13] != "audit_events_20260914" || len(*skipped) != 0 {
			t.Fatalf("dropped = %v, skipped = %v", dropped, *skipped)
		}
	})
	t.Run("a day inside the window is kept", func(t *testing.T) {
		t.Parallel()
		inWindow := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC) // ends Oct 3, after the Sep 30 03:00 cutoff
		parts := &fakePartitions{parts: []partitioning.Partition{{Name: "audit_events_20261002", From: inWindow, Until: inWindow.AddDate(0, 0, 1)}}}
		r, _ := newRetain(parts, &fakeManifest{have: map[time.Time]bool{inWindow: true}}, now, 14)
		dropped, err := r.Run(ctx)
		if err != nil || len(dropped) != 0 {
			t.Fatalf("dropped = %v, %v; want none", dropped, err)
		}
	})
	t.Run("a manifest that fails validation holds only its day", func(t *testing.T) {
		t.Parallel()
		parts := &fakePartitions{parts: all[:3]}
		manifests := &fakeManifest{have: have, invalid: map[time.Time]string{day(2): "object x has 3 rows, manifest says 4"}}
		r, skipped := newRetain(parts, manifests, now, 14)
		dropped, err := r.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(dropped) != 2 || dropped[0] != "audit_events_20260901" || dropped[1] != "audit_events_20260903" {
			t.Fatalf("dropped = %v", dropped)
		}
		if len(*skipped) != 1 || (*skipped)[0] != "audit_events_20260902:object x has 3 rows, manifest says 4" {
			t.Fatalf("skipped = %v", *skipped)
		}
	})
	t.Run("a cursor behind the day holds it", func(t *testing.T) {
		t.Parallel()
		parts := &fakePartitions{parts: all[:3]}
		r, skipped := newRetain(parts, &fakeManifest{have: have}, day(2), 14) // passed Sep 1 only
		dropped, err := r.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(dropped) != 1 || dropped[0] != "audit_events_20260901" || len(*skipped) != 2 {
			t.Fatalf("dropped = %v, skipped = %v", dropped, *skipped)
		}
	})
	t.Run("a store failure stops the run", func(t *testing.T) {
		t.Parallel()
		parts := &fakePartitions{parts: all[:3]}
		r, _ := newRetain(parts, &fakeManifest{have: have, err: errors.New("s3 down")}, now, 14)
		if dropped, err := r.Run(ctx); err == nil || len(dropped) != 0 {
			t.Fatalf("dropped = %v, err = %v; want an error and no drop", dropped, err)
		}
	})
}

// TestRetainDropWithoutOffload: the opt-out drops on the age condition alone.
// It needs no cursor and no manifest check, still honours the window and the
// cap, reports each drop, and a dry run reports nothing.
func TestRetainDropWithoutOffload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC)
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }
	partition := func(from time.Time) partitioning.Partition {
		return partitioning.Partition{Name: partitioning.PartitionName("audit_events", partitioning.Daily, from), From: from, Until: from.AddDate(0, 0, 1)}
	}
	// Sep 1 and 2 are past the 45d window plus a day; Oct 2 and today are not.
	parts := []partitioning.Partition{partition(day(9, 1)), partition(day(9, 2)), partition(day(10, 2)), partition(day(11, 15))}

	newRetain := func(dry bool, dropped *[]string) *Retain {
		return &Retain{
			Table: "audit_events", Stream: "audit", SinkName: "s3",
			Partitions: &fakePartitions{parts: parts},
			// No Cursor and no Manifest: the opt-out must not touch them.
			DropWithoutOffload: true,
			Retention:          45 * 24 * time.Hour, Grace: 24 * time.Hour, MaxPartitions: 14, DryRun: dry,
			Now:       func() time.Time { return now },
			OnDropped: func(_ context.Context, p partitioning.Partition) { *dropped = append(*dropped, p.Name) },
		}
	}

	var seen []string
	got, err := newRetain(false, &seen).Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) != 2 || got[0] != "audit_events_20260901" || got[1] != "audit_events_20260902" {
		t.Fatalf("dropped = %v, want Sep 1 and Sep 2 only", got)
	}
	if len(seen) != 2 || seen[0] != got[0] || seen[1] != got[1] {
		t.Fatalf("OnDropped saw %v, want the dropped partitions %v", seen, got)
	}

	var dryseen []string
	got, err = newRetain(true, &dryseen).Run(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("dry run = %v, %v; want the two droppable days", got, err)
	}
	if len(dryseen) != 0 {
		t.Fatalf("a dry run reported drops: %v", dryseen)
	}
}

// TestRetainNeedsTheGateUnlessOptedOut: without the opt-out a missing cursor or
// manifest check is an error, never an open gate.
func TestRetainNeedsTheGateUnlessOptedOut(t *testing.T) {
	t.Parallel()
	r := &Retain{
		Table: "audit_events", Stream: "audit", SinkName: "s3",
		Partitions: &fakePartitions{}, Retention: 45 * 24 * time.Hour,
	}
	if dropped, err := r.Run(context.Background()); err == nil || len(dropped) != 0 {
		t.Fatalf("Run = %v, %v; want an error and no drop", dropped, err)
	}
}

// TestRetainMonthlyPartitions covers a partition spanning a month (ADR 0037):
// every day of it must verify, and the cap counts its days.
func TestRetainMonthlyPartitions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	feb, mar := jan.AddDate(0, 1, 0), jan.AddDate(0, 2, 0)
	parts := []partitioning.Partition{
		{Name: "audit_events_202601", From: jan, Until: feb},
		{Name: "audit_events_202602", From: feb, Until: mar},
		{Name: "audit_events_202603", From: mar, Until: mar.AddDate(0, 1, 0)},
	}
	held := sealed(jan, feb, mar)
	delete(held, jan.AddDate(0, 0, 16))

	for _, tt := range []struct {
		name    string
		have    map[time.Time]bool
		limit   int
		want    []string
		skipped []string
	}{
		{"one bad day holds its month", held, -1, []string{"audit_events_202602", "audit_events_202603"}, []string{"audit_events_202601:2026-01-17: manifest missing"}},
		{"a month past the cap still drops", sealed(jan, feb, mar), 14, []string{"audit_events_202601"}, nil},
		{"zero means one day", sealed(jan, feb, mar), 0, []string{"audit_events_202601"}, nil},
		{"the cap counts days across months", sealed(jan, feb, mar), 32, []string{"audit_events_202601", "audit_events_202602"}, nil},
		{"no cap drains every month", sealed(jan, feb, mar), -1, []string{"audit_events_202601", "audit_events_202602", "audit_events_202603"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var skipped []string
			r := &Retain{
				Table: "audit_events", Stream: "audit", SinkName: "s3",
				Partitions: &fakePartitions{parts: parts}, Cursor: &fakeCursor{at: now}, Manifest: &fakeManifest{have: tt.have},
				Retention: 45 * 24 * time.Hour, MaxPartitions: tt.limit,
				Now:    func() time.Time { return now },
				OnSkip: func(p, reason string) { skipped = append(skipped, p+":"+reason) },
			}
			dropped, err := r.Run(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(dropped, tt.want) || !slices.Equal(skipped, tt.skipped) {
				t.Fatalf("dropped = %v, skipped = %v; want %v, %v", dropped, skipped, tt.want, tt.skipped)
			}
		})
	}
}
