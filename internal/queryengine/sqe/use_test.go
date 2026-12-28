package sqe_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/maltzsama/baleia/internal/queryengine"
)

// ending records how a statement ends, and can fail to.
type ending struct {
	sink
	columns, ends int
	fail          error
}

func (e *ending) Begin(s *arrow.Schema) error { e.columns = s.NumFields(); return nil }
func (e *ending) End(queryengine.Stats) error { e.ends++; return e.fail }

// sends runs sql and asserts that sent is what reached the server.
func sends(t *testing.T, server *stub, s queryengine.Session, sql, sent string) {
	t.Helper()
	before := len(server.seen(sent))
	if err := run(s, sql, sink{}); err != nil {
		t.Errorf("%q: %v", sql, err)
	} else if got := len(server.seen(sent)) - before; got != 3 {
		t.Errorf("%q: %d calls of %q, want 3", sql, got, sent)
	}
}

// moves runs a USE or SET CATALOG, of which the server must hear nothing.
func moves(t *testing.T, server *stub, s queryengine.Session, sql string) {
	t.Helper()
	before := server.total()
	var started []queryengine.QueryHandle
	out := &ending{columns: -1}
	cb := queryengine.Callbacks{OnStart: func(h queryengine.QueryHandle) { started = append(started, h) }}
	if err := s.Execute(context.Background(), sql, cb, out); err != nil {
		t.Errorf("%q: %v", sql, err)
	}
	if len(started) != 1 || started[0].EngineID == "" || out.columns != 0 || out.ends != 1 {
		t.Errorf("%q: started %v, %d columns, %d ends; want one empty result", sql, started, out.columns, out.ends)
	}
	if server.total() != before {
		t.Errorf("%q reached the server", sql)
	}
}

func TestUseMovesOneSessionOfAToken(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	spec := st.user("oidc", userToken("alice"))
	spec.AllowedCatalogs = []string{"lake", "sales"}
	spec.Catalog, spec.Schema = "lake", []string{"s"}
	moved, other := open(t, e, spec), open(t, e, spec)
	unmoved := func() {
		t.Helper()
		sends(t, server, other, `SELECT * FROM t`, `SELECT * FROM "lake"."s".t`)
	}

	moves(t, server, moved, `USE sales.Finance`)
	sends(t, server, moved, `SELECT * FROM t`, `SELECT * FROM "sales"."Finance".t`)
	unmoved()
	// The schema alone keeps the catalog, and the catalog alone the schema.
	moves(t, server, moved, `USE x;`)
	sends(t, server, moved, `SELECT * FROM t`, `SELECT * FROM "sales"."x".t`)
	moves(t, server, moved, `SET CATALOG lake`)
	sends(t, server, moved, `SELECT * FROM t`, `SELECT * FROM "lake"."x".t`)
	moves(t, server, moved, `USE CATALOG "sales"`)
	sends(t, server, moved, `SHOW TABLES`, `SHOW TABLES IN "sales"."x"`)
	sends(t, server, moved, `CALL system.table_health(table => 't')`, `CALL system.table_health(table => 'sales.x.t')`)
	// Through the Manager's wrapper, as a run asks.
	if catalog, schema, ok := moved.(queryengine.SessionLocator).Location(); catalog != "sales" || schema != "x" || !ok {
		t.Errorf("Location = %q, %q, %t, want sales, x", catalog, schema, ok)
	}
	unmoved()
}

func TestUseThatFailsMovesNothing(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	spec := st.user("oidc", userToken("alice"))
	spec.AllowedCatalogs = []string{"lake"}
	spec.Catalog, spec.Schema = "lake", []string{"s"}
	s := open(t, e, spec)

	calls := server.total()
	for sql, code := range map[string]queryengine.ErrorCode{
		`USE sales.x`:           queryengine.CodeNotFound,
		`SET CATALOG sales`:     queryengine.CodeNotFound,
		`USE CATALOG sales`:     queryengine.CodeNotFound,
		`USE Lake.x`:            queryengine.CodeNotFound,
		`USE lake.x.y`:          queryengine.CodeSyntax,
		`SET CATALOG 'lake'`:    queryengine.CodeSyntax,
		`EXPLAIN USE x`:         queryengine.CodeSyntax,
		`EXPLAIN SET CATALOG x`: queryengine.CodeSyntax,
	} {
		err := run(s, sql, sink{})
		if queryengine.CodeOf(err) != code {
			t.Errorf("%q = %v, want %s", sql, err, code)
		}
		if code == queryengine.CodeNotFound && !strings.Contains(err.Error(), "does not exist") {
			t.Errorf("%q = %v, want the error of an unknown catalog", sql, err)
		}
	}
	if server.total() != calls {
		t.Error("a refused statement reached the server")
	}
	failed := errors.New("no room")
	if err := s.Execute(context.Background(), `USE x`, queryengine.Callbacks{}, &ending{fail: failed}); !errors.Is(err, failed) {
		t.Errorf("USE with a failing sink = %v", err)
	}
	sends(t, server, s, `SELECT * FROM t`, `SELECT * FROM "lake"."s".t`)
}

func TestCatalogThatLeavesTheScopeAfterUse(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	workspace := []string{"lake", "sales"}
	spec := st.user("oidc", userToken("alice"))
	spec.AllowedCatalogs = nil
	spec.AllowedCatalogsSource = func(context.Context) ([]string, error) { return workspace, nil }
	spec.Catalog, spec.Schema = "lake", []string{"s"}
	s := open(t, e, spec)

	moves(t, server, s, `USE sales.x`)
	workspace = []string{"lake"}
	calls := server.total()
	for _, sql := range []string{`SELECT * FROM t`, `SHOW TABLES`, `SET CATALOG sales`} {
		if err := run(s, sql, sink{}); queryengine.CodeOf(err) != queryengine.CodeNotFound {
			t.Errorf("%q after the catalog left the workspace: %v", sql, err)
		}
	}
	if server.total() != calls {
		t.Error("a refused statement reached the server")
	}
	moves(t, server, s, `SET CATALOG lake`)
	sends(t, server, s, `SELECT * FROM t`, `SELECT * FROM "lake"."x".t`)
}
