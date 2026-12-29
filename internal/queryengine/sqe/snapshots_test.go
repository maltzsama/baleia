package sqe_test

import (
	"math"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/queryengine"
)

func snapshotReader(t *testing.T, e queryengine.Engine) queryengine.IcebergSnapshotReader {
	t.Helper()
	r, ok := queryengine.As[queryengine.IcebergSnapshotReader](e)
	if !ok || !e.Capabilities().SupportsTimeTravel {
		t.Fatal("the engine does not read snapshots")
	}
	return r
}

// The statements pass a session as they are written: it can tell every table
// they name, and completes nothing (#1532).
func TestIcebergSnapshotStatements(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	alice := st.user("oidc", userToken("alice"))
	alice.AllowedCatalogs = []string{"lake"}
	alice.Catalog, alice.Schema = "lake", []string{"other"}
	alice.ReadOnly = true
	s := open(t, e, alice)
	reader := snapshotReader(t, e)

	id := int64(math.MaxInt64)
	const (
		at   = `CAST(round(to_unixtime(committed_at) * 1000) AS bigint)`
		head = `SELECT CAST(snapshot_id AS varchar), CAST(ms AS varchar), operation, CAST(parent_id AS varchar), summary ` +
			`FROM (SELECT snapshot_id, ` + at + ` AS ms, operation, parent_id, summary, ` +
			`row_number() OVER (ORDER BY committed_at DESC, snapshot_id DESC) AS rn FROM `
	)
	for name, tt := range map[string]struct {
		table []string
		page  queryengine.IcebergSnapshotPage
		want  string
		refs  string
	}{
		"first page": {
			[]string{"lake", "sales", "orders"},
			queryengine.IcebergSnapshotPage{Limit: 26, MaxRefs: 1000},
			head + `"lake"."sales"."orders$snapshots") AS page WHERE rn <= 26 ORDER BY rn`, `"lake"."sales"."orders$refs"`,
		},
		"next page": {
			[]string{"lake", "sales", "orders"},
			queryengine.IcebergSnapshotPage{Limit: 26, MaxRefs: 1000, After: &queryengine.IcebergSnapshotKey{CommittedMs: 1800000000123, SnapshotID: id}},
			head + `"lake"."sales"."orders$snapshots" WHERE ` + at + ` < 1800000000123 OR (` + at +
				` = 1800000000123 AND snapshot_id < 9223372036854775807)) AS page WHERE rn <= 26 ORDER BY rn`, `"lake"."sales"."orders$refs"`,
		},
		"one snapshot of a name that needs quotes": {
			[]string{"lake", "a", "b", `My "t"`},
			queryengine.IcebergSnapshotPage{Limit: 1, MaxRefs: 1, ID: &id},
			head + `"lake"."a.b"."My ""t""$snapshots" WHERE snapshot_id = 9223372036854775807) AS page WHERE rn <= 1 ORDER BY rn`,
			`"lake"."a.b"."My ""t""$refs"`,
		},
	} {
		got, err := reader.IcebergSnapshotStatements(tt.table, tt.page)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Snapshots != tt.want {
			t.Errorf("%s: snapshots = %s\nwant %s", name, got.Snapshots, tt.want)
		}
		if want := "SELECT name, type, CAST(snapshot_id AS varchar) FROM " + tt.refs + " WHERE name = 'main'"; got.Refs != want {
			t.Errorf("%s: refs = %s\nwant %s", name, got.Refs, want)
		}
		for _, sql := range []string{got.Snapshots, got.Refs} {
			if err := run(s, sql, sink{}); err != nil {
				t.Errorf("%s: %v", sql, err)
			} else if len(server.seen(sql)) == 0 {
				t.Errorf("not sent as written: %s", sql)
			}
		}
	}

	page := queryengine.IcebergSnapshotPage{Limit: 1, MaxRefs: 1}
	for _, table := range [][]string{nil, {"lake", "orders"}, {"lake", "x\x00y", "t"}} {
		if _, err := reader.IcebergSnapshotStatements(table, page); err == nil {
			t.Errorf("the name %q was accepted", table)
		}
	}
	for _, page := range []queryengine.IcebergSnapshotPage{{Limit: 1}, {MaxRefs: 1}} {
		if _, err := reader.IcebergSnapshotStatements([]string{"lake", "sales", "orders"}, page); err == nil {
			t.Errorf("the page %+v was accepted", page)
		}
	}
}

func TestTimeTravelSQL(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	alice := st.user("oidc", userToken("alice"))
	alice.AllowedCatalogs = []string{"lake"}
	s := open(t, e, alice)
	reader := snapshotReader(t, e)

	got, err := reader.TimeTravelSQL([]string{"lake", "sales", "orders"}, math.MaxInt64)
	if want := "SELECT *\nFROM lake.sales.orders FOR VERSION AS OF 9223372036854775807"; err != nil || got != want {
		t.Fatalf("time travel = %q, %v; want %q", got, err, want)
	}
	if err := run(s, got, sink{}); err != nil || len(server.seen(got)) == 0 {
		t.Errorf("not sent as written: %v", err)
	}
	for _, table := range [][]string{
		nil, {"lake", "orders"}, {"lake", "a", "b", "orders"}, {"lake", "a.b", "orders"},
		{"lake", "sales", "Orders"}, {"lake", "sales", "my orders"}, {"my-lake", "sales", "orders"},
	} {
		if sql, err := reader.TimeTravelSQL(table, 1); err == nil || !strings.Contains(err.Error(), "invalid table name") {
			t.Errorf("time travel of %q = %q, %v; want an error", table, sql, err)
		}
	}
}
