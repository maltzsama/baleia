package lookup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// fakeStore serves rows already in name order, as the real store does, and
// records the last query it was asked.
type fakeStore struct {
	rows []Row
	got  Query
	err  error
}

func (f *fakeStore) LookupRows(_ context.Context, q Query) ([]Row, error) {
	f.got = q
	if f.err != nil {
		return nil, f.err
	}
	var out []Row
	for _, row := range f.rows {
		if q.HasAfter && !(row.Name > q.AfterName || (row.Name == q.AfterName && row.ID > q.AfterID)) {
			continue
		}
		out = append(out, row)
		if len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

func rows(n int) []Row {
	out := make([]Row, n)
	for i := range out {
		out[i] = Row{ID: uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprint(i))).String(), Name: fmt.Sprintf("name-%02d", i)}
	}
	return out
}

func TestService_Search(t *testing.T) {
	t.Parallel()

	t.Run("pages by keyset and ends with no cursor", func(t *testing.T) {
		t.Parallel()
		store := &fakeStore{rows: rows(5)}
		svc := New(store)

		first, err := svc.Search(context.Background(), KindTeam, "", "", 2)
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		if len(first.Items) != 2 || first.NextCursor == "" {
			t.Fatalf("first page = %d items, cursor %q; want 2 and a cursor", len(first.Items), first.NextCursor)
		}
		if store.got.Limit != 3 {
			t.Errorf("store limit = %d, want one more than the page to tell there is a next one", store.got.Limit)
		}

		var seen []string
		page := first
		for {
			for _, item := range page.Items {
				seen = append(seen, item.Name)
			}
			if page.NextCursor == "" {
				break
			}
			page, err = svc.Search(context.Background(), KindTeam, "", page.NextCursor, 2)
			if err != nil {
				t.Fatalf("Search next: %v", err)
			}
		}
		want := []string{"name-00", "name-01", "name-02", "name-03", "name-04"}
		if strings.Join(seen, ",") != strings.Join(want, ",") {
			t.Errorf("walked %v, want %v", seen, want)
		}
	})

	t.Run("a last page that is exactly full has no cursor", func(t *testing.T) {
		t.Parallel()
		page, err := New(&fakeStore{rows: rows(2)}).Search(context.Background(), KindUser, "", "", 2)
		if err != nil || page.NextCursor != "" || len(page.Items) != 2 {
			t.Fatalf("Search = %+v, %v; want 2 items and no cursor", page, err)
		}
	})

	t.Run("passes the text trimmed and the default limit", func(t *testing.T) {
		t.Parallel()
		store := &fakeStore{}
		if _, err := New(store).Search(context.Background(), KindEngine, "  trino  ", "", 0); err != nil {
			t.Fatalf("Search: %v", err)
		}
		if store.got.Text != "trino" || store.got.Limit != DefaultLimit+1 || store.got.Kind != KindEngine {
			t.Errorf("store asked %+v", store.got)
		}
	})

	t.Run("counts the length of the text in characters, not bytes", func(t *testing.T) {
		t.Parallel()
		svc := New(&fakeStore{})
		if _, err := svc.Search(context.Background(), KindTeam, strings.Repeat("é", MaxQuery), "", 1); err != nil {
			t.Errorf("%d characters (%d bytes) were refused: %v", MaxQuery, 2*MaxQuery, err)
		}
		var invalid *InvalidError
		if _, err := svc.Search(context.Background(), KindTeam, strings.Repeat("é", MaxQuery+1), "", 1); !errors.As(err, &invalid) {
			t.Errorf("%d characters were not refused: %v", MaxQuery+1, err)
		}
	})

	t.Run("refuses what it cannot serve", func(t *testing.T) {
		t.Parallel()
		cases := map[string]struct {
			kind   Kind
			text   string
			cursor string
			limit  int
		}{
			"unknown kind":     {kind: "catalog", limit: 5},
			"limit too small":  {kind: KindTeam, limit: -1},
			"limit too large":  {kind: KindTeam, limit: MaxLimit + 1},
			"text too long":    {kind: KindTeam, text: strings.Repeat("a", MaxQuery+1)},
			"cursor not b64":   {kind: KindTeam, cursor: "%%%"},
			"cursor not json":  {kind: KindTeam, cursor: "bm90LWpzb24"},
			"cursor id not id": {kind: KindTeam, cursor: encodeCursor(Row{Name: "a", ID: "'; drop table x"})},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				store := &fakeStore{}
				_, err := New(store).Search(context.Background(), tc.kind, tc.text, tc.cursor, tc.limit)
				var invalid *InvalidError
				if !errors.As(err, &invalid) {
					t.Fatalf("Search error = %v, want an InvalidError", err)
				}
			})
		}
	})

	t.Run("wraps a store failure", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("boom")
		_, err := New(&fakeStore{err: boom}).Search(context.Background(), KindTeam, "", "", 1)
		if !errors.Is(err, boom) {
			t.Fatalf("Search error = %v, want it to wrap the store's", err)
		}
	})
}

func TestService_Resolve(t *testing.T) {
	t.Parallel()

	id := uuid.New()
	store := &fakeStore{rows: []Row{{ID: id.String(), Name: "Ada"}}}
	got, err := New(store).Resolve(context.Background(), KindUser, []uuid.UUID{id})
	if err != nil || len(got) != 1 || got[0].Name != "Ada" {
		t.Fatalf("Resolve = %v, %v", got, err)
	}
	if len(store.got.IDs) != 1 || store.got.IDs[0] != id.String() || store.got.Limit != 1 {
		t.Errorf("store asked %+v, want exactly the id", store.got)
	}

	tooMany := make([]uuid.UUID, MaxIDs+1)
	for _, tc := range []struct {
		name string
		kind Kind
		ids  []uuid.UUID
	}{
		{"no ids", KindUser, nil},
		{"too many ids", KindUser, tooMany},
		{"unknown kind", "catalog", []uuid.UUID{id}},
	} {
		var invalid *InvalidError
		if _, err := New(store).Resolve(context.Background(), tc.kind, tc.ids); !errors.As(err, &invalid) {
			t.Errorf("%s: error = %v, want an InvalidError", tc.name, err)
		}
	}
}
