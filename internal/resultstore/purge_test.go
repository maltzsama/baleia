package resultstore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/storage"
)

var cutoff = time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)

func stored(objects *fakeObjects, keys *fakeKeys, name string, age time.Duration, withKey bool) {
	at := cutoff.Add(-age)
	objects.objects[name] = fakeObject{data: []byte("12345"), modified: at}
	if withKey {
		keys.rows[name] = fakeKey{created: at}
	}
}

// TestPurge_Boundaries: only what is older than the cutoff goes, with or
// without a key, and nothing outside query-results/.
func TestPurge_Boundaries(t *testing.T) {
	t.Parallel()
	s, objects, keys := testStore(t)
	stored(objects, keys, "query-results/e/0/old.arrow.enc", time.Second, true)
	stored(objects, keys, "query-results/e/0/at.arrow.enc", 0, true)
	stored(objects, keys, "query-results/e/0/new.arrow.enc", -time.Second, true)
	stored(objects, keys, "query-results/e/0/orphan.arrow.enc", time.Hour, false)
	stored(objects, keys, "query-results/e/0/0.arrow", 30*24*time.Hour, false)
	stored(objects, keys, "query-results/e/0/1.arrow", -time.Hour, false)
	stored(objects, keys, "audit/audit/2020/01/01/manifest.json", 1000*24*time.Hour, false)
	stored(objects, keys, "data-policies/bundles/x.tar.gz", 1000*24*time.Hour, false)
	keys.rows["query-results/e/0/never-uploaded.arrow.enc"] = fakeKey{created: cutoff.Add(-time.Minute)}

	st, err := s.Purge(context.Background(), cutoff, 1000, func(PurgeStats) {})
	if err != nil {
		t.Fatal(err)
	}
	if st != (PurgeStats{Keys: 2, Objects: 3, Bytes: 15}) {
		t.Errorf("stats = %+v", st)
	}
	got := objects.keys()
	slices.Sort(got)
	want := []string{
		"audit/audit/2020/01/01/manifest.json", "data-policies/bundles/x.tar.gz",
		"query-results/e/0/1.arrow", "query-results/e/0/at.arrow.enc", "query-results/e/0/new.arrow.enc",
	}
	if !slices.Equal(got, want) {
		t.Errorf("left %v", got)
	}
	if len(keys.rows) != 2 {
		t.Errorf("left %d keys, want those of the 2 newer results", len(keys.rows))
	}
}

// TestPurge_Failures: an object that cannot be deleted does not stop the
// others, and its key is gone anyway.
func TestPurge_Failures(t *testing.T) {
	t.Parallel()
	s, objects, keys := testStore(t)
	const n = 2500
	for i := range n {
		stored(objects, keys, fmt.Sprintf("query-results/e/%05d", i), time.Hour, true)
	}
	denied := errors.New("denied")
	objects.deleteErr["query-results/e/00000"] = denied
	objects.deleteErr["query-results/e/01500"] = denied

	calls := 0
	st, err := s.Purge(context.Background(), cutoff, 1_000_000, func(PurgeStats) { calls++ })
	if err != nil {
		t.Fatal(err)
	}
	if st.Objects != n-2 || st.Failed != 2 || st.Bytes != 5*(n-2) || st.Keys != n || !errors.Is(st.DeleteError, denied) || st.More {
		t.Errorf("stats = %+v", st)
	}
	if len(objects.objects) != 2 || len(keys.rows) != 0 {
		t.Errorf("left %d objects and %d keys", len(objects.objects), len(keys.rows))
	}
	if !slices.Equal(objects.batches, []int{1000, 1000, 500}) || calls < 6 {
		t.Errorf("batches = %v, progress calls = %d", objects.batches, calls)
	}
}

// TestPurge_Limit: a large backlog is deleted a pass at a time, and objects
// that cannot be deleted do not use up a pass.
func TestPurge_Limit(t *testing.T) {
	t.Parallel()
	s, objects, keys := testStore(t)
	for i := range 10 {
		stored(objects, keys, fmt.Sprintf("query-results/e/%02d", i), time.Hour, true)
	}
	for i := range 4 {
		objects.deleteErr[fmt.Sprintf("query-results/e/%02d", i)] = errors.New("locked")
	}
	var passes []int
	for range 5 {
		st, err := s.Purge(context.Background(), cutoff, 3, func(PurgeStats) {})
		if err != nil {
			t.Fatal(err)
		}
		passes = append(passes, st.Objects)
		if !st.More {
			break
		}
	}
	if !slices.Equal(passes, []int{3, 3, 0}) || len(objects.objects) != 4 {
		t.Errorf("passes deleted %v, left %d", passes, len(objects.objects))
	}
}

func TestPurge_Errors(t *testing.T) {
	t.Parallel()
	s, objects, keys := testStore(t)
	stored(objects, keys, "query-results/e/old", time.Hour, true)

	// A database failure does not keep the objects in the bucket.
	keys.expireErr = errors.New("db down")
	st, err := s.Purge(context.Background(), cutoff, 100, func(PurgeStats) {})
	if !errors.Is(err, keys.expireErr) || st.Objects != 1 {
		t.Errorf("Purge = %+v, %v", st, err)
	}

	keys.expireErr, objects.listErr = nil, errors.New("list failed")
	stored(objects, keys, "query-results/e/older", time.Hour, true)
	st, err = s.Purge(context.Background(), cutoff, 100, func(PurgeStats) {})
	if !errors.Is(err, objects.listErr) || st.Objects != 1 || st.Keys != 2 {
		t.Errorf("what was listed before the failure: %+v, %v", st, err)
	}
}

// TestPurge_MakesResultsUnreadable: a purged result reads as no longer stored,
// even while its object cannot be deleted.
func TestPurge_MakesResultsUnreadable(t *testing.T) {
	t.Parallel()
	s, objects, _ := testStore(t)
	key := put(t, s, []byte("rows"))
	objects.deleteErr[key] = errors.New("locked")
	if _, err := s.Purge(context.Background(), time.Now().Add(time.Hour), 100, func(PurgeStats) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(context.Background(), key); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("Open = %v, want storage.ErrNotFound", err)
	}
}
