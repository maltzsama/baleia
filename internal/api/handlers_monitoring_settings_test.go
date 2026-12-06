package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/pollintervals"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
)

// fakePollScheduler records the intervals the handler asks Temporal for.
type fakePollScheduler struct {
	calls []pollintervals.Intervals
	// ctxErrs is each call's context error: nil unless the caller's context
	// was already canceled.
	ctxErrs []error
	// budgets is how long each call had before its context's deadline.
	budgets []time.Duration
	err     error
	// failFirstOnly fails the first call and lets the rest through, as a
	// schedule update that half-applied and then recovers.
	failFirstOnly bool
}

func (f *fakePollScheduler) ApplyPollIntervals(ctx context.Context, p pollintervals.Intervals) error {
	f.calls = append(f.calls, p)
	f.ctxErrs = append(f.ctxErrs, ctx.Err())
	if dl, ok := ctx.Deadline(); ok {
		f.budgets = append(f.budgets, time.Until(dl))
	} else {
		f.budgets = append(f.budgets, -1)
	}
	if f.failFirstOnly && len(f.calls) > 1 {
		return nil
	}
	return f.err
}

// failingSetStore is the real store whose save fails, to prove the schedules
// are put back.
type failingSetStore struct{ *repo.Repo }

func (f failingSetStore) LockMonitoringSetting(ctx context.Context, fn func(context.Context, model.MonitoringSetting, repo.MonitoringSave) error) error {
	return f.Repo.LockMonitoringSetting(ctx, func(section context.Context, cur model.MonitoringSetting, _ repo.MonitoringSave) error {
		return fn(section, cur, func(int, int, db.UUID) (model.MonitoringSetting, error) {
			return model.MonitoringSetting{}, errors.New("write failed")
		})
	})
}

// commitFailsStore commits the section and then reports an error, as a commit
// whose acknowledgement was lost does.
type commitFailsStore struct{ *repo.Repo }

func (f commitFailsStore) LockMonitoringSetting(ctx context.Context, fn func(context.Context, model.MonitoringSetting, repo.MonitoringSave) error) error {
	if err := f.Repo.LockMonitoringSetting(ctx, fn); err != nil {
		return err
	}
	return errors.New("commit failed")
}

type monitoringFixture struct {
	h         *API
	sched     *fakePollScheduler
	adminCtx  context.Context
	memberCtx context.Context
	q         *repo.Repo
}

func newMonitoringFixture(t *testing.T, schedulesEnabled bool, wrap func(*repo.Repo) db.Querier) monitoringFixture {
	t.Helper()
	pool := testdb.New(t)
	q := repo.New(pool)
	ctx := context.Background()
	// testAPI replaces queries with the store when it has one, so a wrapped
	// store is passed without it.
	var queries db.Querier = q
	var store = pool
	if wrap != nil {
		queries, store = wrap(q), nil
	}
	h := testAPI(handlerFields{
		queries: queries, store: store, tx: storeTx{db: pool},
		catalogCache: NewTTLStore[[]workspaceCatalogEntry](time.Minute),
		settings:     Settings{Ops: OpsSettings{SchedulesEnabled: schedulesEnabled}},
	})
	sched := &fakePollScheduler{}
	h.pollSchedules = sched

	pw := "x"
	admin, err := q.CreateUser(ctx, db.CreateUserParams{Name: "admin", Email: "mon-admin@t", PasswordHash: &pw, Role: "admin", AuthProvider: "local"})
	if err != nil {
		t.Fatal(err)
	}
	member, err := q.CreateUser(ctx, db.CreateUserParams{Name: "member", Email: "mon-member@t", PasswordHash: &pw, Role: "member", AuthProvider: "local"})
	if err != nil {
		t.Fatal(err)
	}
	return monitoringFixture{
		h: h, sched: sched, q: q,
		adminCtx:  ctxAs(idString(admin.ID), admin.Role),
		memberCtx: ctxAs(idString(member.ID), member.Role),
	}
}

func (f monitoringFixture) get(t *testing.T) MonitoringSettings {
	t.Helper()
	got, err := f.h.GetMonitoringSettings(f.adminCtx, GetMonitoringSettingsRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	resp, ok := got.(GetMonitoringSettings200JSONResponse)
	if !ok {
		t.Fatalf("get = %T, want 200", got)
	}
	return MonitoringSettings(resp)
}

func putBody(cluster, query int) PutMonitoringSettingsRequestObject {
	return PutMonitoringSettingsRequestObject{Body: &UpdateMonitoringSettingsRequest{ClusterPollSeconds: cluster, QueryPollSeconds: query}}
}

// TestMonitoringSettings_Defaults: an install that never saved anything
// reports the defaults and the bounds, and only an administrator may read.
func TestMonitoringSettings_Defaults(t *testing.T) {
	t.Parallel()
	f := newMonitoringFixture(t, true, nil)

	got := f.get(t)
	if got.ClusterPollSeconds != 30 || got.QueryPollSeconds != 30 || got.MinSeconds != 5 || got.MaxSeconds != 600 || got.DefaultSeconds != 30 {
		t.Fatalf("defaults = %+v", got)
	}
	if got.UpdatedAt != nil {
		t.Errorf("updated_at = %v, want absent before the first save", got.UpdatedAt)
	}
	res, err := f.h.GetMonitoringSettings(f.memberCtx, GetMonitoringSettingsRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(GetMonitoringSettings403JSONResponse); !ok {
		t.Fatalf("member get = %T, want 403", res)
	}
}

// TestPutMonitoringSettings_Save: a valid save reaches the schedules, is
// stored, and is what the next read returns.
func TestPutMonitoringSettings_Save(t *testing.T) {
	t.Parallel()
	f := newMonitoringFixture(t, true, nil)

	res, err := f.h.PutMonitoringSettings(f.adminCtx, putBody(15, 120))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(PutMonitoringSettings200JSONResponse); !ok {
		t.Fatalf("put = %T, want 200", res)
	}
	// The schedule call is bounded, so it cannot outlive the settings lock.
	if len(f.sched.budgets) != 1 || f.sched.budgets[0] <= 0 || f.sched.budgets[0] > 20*time.Second {
		t.Errorf("schedule call budget = %v, want a deadline of at most 20s", f.sched.budgets)
	}
	want := pollintervals.Intervals{Cluster: 15 * time.Second, Query: 2 * time.Minute}
	if len(f.sched.calls) != 1 || f.sched.calls[0] != want {
		t.Fatalf("schedule calls = %+v, want one call with %+v", f.sched.calls, want)
	}
	if got := f.get(t); got.ClusterPollSeconds != 15 || got.QueryPollSeconds != 120 || got.UpdatedAt == nil {
		t.Fatalf("stored = %+v", got)
	}
}

// TestPutMonitoringSettings_Refused: nothing is saved or scheduled when the
// request is refused, whatever the reason.
func TestPutMonitoringSettings_Refused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		member     bool
		schedErr   error
		body       PutMonitoringSettingsRequestObject
		wantFields []string
		want       string
	}{
		{name: "member", member: true, body: putBody(15, 15), want: "403"},
		{name: "missing body", body: PutMonitoringSettingsRequestObject{}, wantFields: []string{"cluster_poll_seconds", "query_poll_seconds"}, want: "422"},
		{name: "cluster below the floor", body: putBody(4, 30), wantFields: []string{"cluster_poll_seconds"}, want: "422"},
		{name: "query above the ceiling", body: putBody(30, 601), wantFields: []string{"query_poll_seconds"}, want: "422"},
		{name: "both out of range", body: putBody(0, -1), wantFields: []string{"cluster_poll_seconds", "query_poll_seconds"}, want: "422"},
		{name: "temporal down", schedErr: errors.New("temporal down"), body: putBody(15, 15), want: "503"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newMonitoringFixture(t, true, nil)
			f.sched.err = tt.schedErr
			ctx := f.adminCtx
			if tt.member {
				ctx = f.memberCtx
			}
			res, err := f.h.PutMonitoringSettings(ctx, tt.body)
			if err != nil {
				t.Fatal(err)
			}
			switch r := res.(type) {
			case PutMonitoringSettings403JSONResponse:
				if tt.want != "403" {
					t.Fatalf("got 403, want %s", tt.want)
				}
			case PutMonitoringSettings503JSONResponse:
				if tt.want != "503" {
					t.Fatalf("got 503, want %s", tt.want)
				}
			case PutMonitoringSettings422JSONResponse:
				if tt.want != "422" || r.Fields == nil {
					t.Fatalf("got 422 %+v, want %s", r, tt.want)
				}
				var got []string
				for _, fe := range *r.Fields {
					got = append(got, fe.Field)
					if fe.Code == FieldCodeOutOfRange && (fe.Params == nil || (*fe.Params)["min"] != "5" || (*fe.Params)["max"] != "600") {
						t.Errorf("out_of_range params = %v, want min 5 and max 600", fe.Params)
					}
				}
				if len(got) != len(tt.wantFields) {
					t.Fatalf("fields = %v, want %v", got, tt.wantFields)
				}
				for i := range got {
					if got[i] != tt.wantFields[i] {
						t.Fatalf("fields = %v, want %v", got, tt.wantFields)
					}
				}
			default:
				t.Fatalf("unexpected response %T", res)
			}
			if got := f.get(t); got.ClusterPollSeconds != 30 || got.QueryPollSeconds != 30 || got.UpdatedAt != nil {
				t.Errorf("a refused save changed the stored value: %+v", got)
			}
		})
	}
}

// TestPutMonitoringSettings_SchedulesOff: with schedules disabled there is
// nothing to move, so the value is saved without calling Temporal.
func TestPutMonitoringSettings_SchedulesOff(t *testing.T) {
	t.Parallel()
	f := newMonitoringFixture(t, false, nil)

	res, err := f.h.PutMonitoringSettings(f.adminCtx, putBody(20, 40))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(PutMonitoringSettings200JSONResponse); !ok {
		t.Fatalf("put = %T, want 200", res)
	}
	if len(f.sched.calls) != 0 {
		t.Errorf("schedule calls = %+v, want none", f.sched.calls)
	}
	if got := f.get(t); got.ClusterPollSeconds != 20 || got.QueryPollSeconds != 40 {
		t.Fatalf("stored = %+v", got)
	}
}

// TestPutMonitoringSettings_WriteFailsAfterSchedule: the schedules moved
// before the write, so a failed write moves them back.
func TestPutMonitoringSettings_WriteFailsAfterSchedule(t *testing.T) {
	t.Parallel()
	f := newMonitoringFixture(t, true, func(q *repo.Repo) db.Querier { return failingSetStore{q} })

	if _, err := f.h.PutMonitoringSettings(f.adminCtx, putBody(15, 15)); err == nil {
		t.Fatal("want the write error")
	}
	def := pollintervals.Intervals{Cluster: 30 * time.Second, Query: 30 * time.Second}
	want := []pollintervals.Intervals{{Cluster: 15 * time.Second, Query: 15 * time.Second}, def}
	if len(f.sched.calls) != 2 || f.sched.calls[0] != want[0] || f.sched.calls[1] != want[1] {
		t.Fatalf("schedule calls = %+v, want %+v", f.sched.calls, want)
	}
}

// TestPutMonitoringSettings_PartialScheduleFailure: the cluster schedule may
// have moved before the query one failed, so the old intervals are put back
// and nothing is saved.
func TestPutMonitoringSettings_PartialScheduleFailure(t *testing.T) {
	t.Parallel()
	f := newMonitoringFixture(t, true, nil)
	f.sched.err = errors.New("query schedule update failed")
	f.sched.failFirstOnly = true

	res, err := f.h.PutMonitoringSettings(f.adminCtx, putBody(15, 60))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(PutMonitoringSettings503JSONResponse); !ok {
		t.Fatalf("put = %T, want 503", res)
	}
	def := pollintervals.Intervals{Cluster: 30 * time.Second, Query: 30 * time.Second}
	want := []pollintervals.Intervals{{Cluster: 15 * time.Second, Query: 60 * time.Second}, def}
	if len(f.sched.calls) != 2 || f.sched.calls[0] != want[0] || f.sched.calls[1] != want[1] {
		t.Fatalf("schedule calls = %+v, want %+v", f.sched.calls, want)
	}
	if got := f.get(t); got.ClusterPollSeconds != 30 || got.QueryPollSeconds != 30 {
		t.Fatalf("stored = %+v, want the defaults", got)
	}
}

// TestPutMonitoringSettings_CancelAfterSchedules: a request canceled once the
// schedules moved still finishes its save under the lock, so the schedules and
// the stored row end up the same and nothing needs undoing.
func TestPutMonitoringSettings_CancelAfterSchedules(t *testing.T) {
	t.Parallel()
	f := newMonitoringFixture(t, true, nil)
	ctx, cancel := context.WithCancel(f.adminCtx)
	f.h.pollSchedules = cancelAfterApply{inner: f.sched, cancel: cancel}

	if _, err := f.h.PutMonitoringSettings(ctx, putBody(15, 15)); err != nil {
		t.Fatalf("put = %v, want the save to finish", err)
	}
	if len(f.sched.calls) != 1 {
		t.Fatalf("schedule calls = %+v, want only the update", f.sched.calls)
	}
	if got := f.get(t); got.ClusterPollSeconds != 15 || got.QueryPollSeconds != 15 {
		t.Fatalf("stored = %+v, want the saved value", got)
	}
}

// cancelAfterApply cancels the request once the first schedule update is done.
type cancelAfterApply struct {
	inner  *fakePollScheduler
	cancel context.CancelFunc
}

func (c cancelAfterApply) ApplyPollIntervals(ctx context.Context, p pollintervals.Intervals) error {
	err := c.inner.ApplyPollIntervals(ctx, p)
	c.cancel()
	return err
}

// TestPutMonitoringSettings_CommitFails: the schedules moved and the commit
// then failed, so they are reconciled to what the row holds, whichever way the
// commit went.
func TestPutMonitoringSettings_CommitFails(t *testing.T) {
	t.Parallel()
	f := newMonitoringFixture(t, true, func(q *repo.Repo) db.Querier { return commitFailsStore{q} })

	if _, err := f.h.PutMonitoringSettings(f.adminCtx, putBody(15, 60)); err == nil {
		t.Fatal("want the commit error")
	}
	stored, err := f.q.GetMonitoringSetting(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := pollintervals.Of(stored)
	if n := len(f.sched.calls); n < 2 || f.sched.calls[n-1] != want {
		t.Fatalf("schedule calls = %+v, want the last to match the stored row %+v", f.sched.calls, want)
	}
}
