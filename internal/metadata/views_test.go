package metadata

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"

	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
)

// viewCatalog is one namespace, ns, of tables and views; a view's value is its
// column, which is also its version.
type viewCatalog struct {
	connections.MetadataReader
	tables  []string
	views   map[string]string
	broken  string // a view the server cannot serve
	failing string // a view the server fails on
	listErr error
}

func (r *viewCatalog) ListNamespaces(_ context.Context, _ string, parent connections.Namespace) ([]connections.Namespace, error) {
	if len(parent) > 0 {
		return nil, nil
	}
	return []connections.Namespace{{"ns"}}, nil
}

func (r *viewCatalog) ListTables(_ context.Context, catalog string, ns connections.Namespace, _ string) ([]connections.TableRef, string, error) {
	var out []connections.TableRef
	for _, name := range r.tables {
		out = append(out, connections.TableRef{Catalog: catalog, Namespace: ns, Name: name, Type: "TABLE"})
	}
	return out, "", nil
}

func (r *viewCatalog) LoadTable(_ context.Context, t connections.TableRef) (*connections.TableMeta, error) {
	return &connections.TableMeta{Ref: t, Properties: map[string]string{"metadata_location": "table/" + t.Name}}, nil
}

func (r *viewCatalog) ListViews(context.Context, string, connections.Namespace) ([]string, error) {
	var out []string
	for name := range r.views {
		out = append(out, name)
	}
	slices.Sort(out)
	return out, r.listErr
}

func (r *viewCatalog) LoadView(context.Context, string, connections.Namespace, string) (connections.View, error) {
	return connections.View{}, errors.New("the sync does not read a view's SQL")
}

func (r *viewCatalog) LoadViewMeta(_ context.Context, t connections.TableRef) (*connections.TableMeta, error) {
	column := r.views[t.Name]
	switch {
	case t.Name == r.broken:
		return nil, fmt.Errorf("%w: load view", connections.ErrTableUnsupported)
	case t.Name == r.failing:
		return nil, fmt.Errorf("%w: load view", connections.ErrViewFailed)
	case column == "":
		return nil, connections.ErrNotFound
	}
	return &connections.TableMeta{
		Ref:        t,
		Columns:    []connections.Column{{Name: column, NativeType: "long", Position: 1}},
		Properties: map[string]string{"metadata_location": "view/" + t.Name + "/" + column},
	}, nil
}

func (r *viewCatalog) Close() error { return nil }

func TestIcebergSource_Views(t *testing.T) {
	t.Parallel()
	r := &viewCatalog{
		tables: []string{"orders"},
		// orders clashes with the table; dropped was gone before its load.
		views:  map[string]string{"orders": "x", "daily": "day", "dropped": "", "bad": "y"},
		broken: "bad",
	}
	known := func(_ []string, name string) (Known, bool) {
		return Known{Fingerprint: "view/daily/day"}, name == "daily"
	}
	rec := &recorder{}
	if err := (&icebergSource{r: r, catalog: "wh"}).Walk(context.Background(), known, rec); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range rec.tables {
		got = append(got, fmt.Sprintf("%s %s %t %s", s.Name, s.Kind, s.Unchanged, s.Properties[db.TablePropUnsupportedCode]))
	}
	want := []string{"orders table false ", "bad view false refused", "daily  true "}
	if !slices.Equal(got, want) {
		t.Errorf("visited %q, want %q", got, want)
	}

	down := errors.New("server is down")
	r.listErr = down
	if err := (&icebergSource{r: r, catalog: "wh"}).Walk(context.Background(), known, &recorder{}); !errors.Is(err, down) {
		t.Errorf("Walk with a failing view listing = %v", err)
	}
}

func TestSync_Views(t *testing.T) {
	t.Parallel()
	pool := testPool(t)
	cat := testCatalog(t, pool)
	gdb := testGORM(t, pool)
	r := &viewCatalog{tables: []string{"orders"}, views: map[string]string{"daily": "day", "weekly": "week"}}
	s := newSyncer(t, pool, fakeOpener{&icebergSource{r: r, catalog: "wh", logger: slog.New(slog.DiscardHandler)}})
	// stored is "name kind columns" of the live rows.
	stored := func() []string {
		t.Helper()
		if _, err := s.Sync(context.Background(), cat, nil); err != nil {
			t.Fatal(err)
		}
		var rows []model.MetadataTable
		if err := gdb.Where("catalog_id = ? AND removed_at IS NULL", cat).Order("name").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, row := range rows {
			var columns []model.MetadataColumn
			if err := gdb.Where("table_id = ?", row.ID).Find(&columns).Error; err != nil {
				t.Fatal(err)
			}
			line := string(row.Name) + " " + row.Kind
			for _, c := range columns {
				line += " " + string(c.Name)
			}
			out = append(out, line)
		}
		return out
	}
	check := func(step string, want ...string) {
		t.Helper()
		if got := stored(); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", step, got, want)
		}
	}

	check("first pass", "daily view day", "orders table", "weekly view week")
	r.views = map[string]string{"daily": "date"}
	check("changed and dropped", "daily view date", "orders table")

	// A listing the server refuses keeps the views, and the tables still sync.
	r.listErr = fmt.Errorf("%w: 403", connections.ErrViewsUnlisted)
	r.tables = []string{"orders", "items"}
	check("views not listed", "daily view date", "items table", "orders table")

	// A view the server fails on keeps its columns; one never read has none.
	r.listErr, r.failing = nil, "daily"
	r.views["hourly"] = "hour"
	check("a view fails", "daily view date", "hourly view hour", "items table", "orders table")
	r.views = map[string]string{"daily": "date", "new": "n"}
	r.failing = "new"
	check("a new view fails", "daily view date", "items table", "new view", "orders table")
	r.failing = ""
	check("it recovers", "daily view date", "items table", "new view n", "orders table")
	delete(r.views, "new")

	r.tables = []string{"daily"}
	check("a table takes the name of a view", "daily table")

	r.tables, r.failing = nil, "daily"
	check("a view that fails takes the name of a table", "daily view")
}
