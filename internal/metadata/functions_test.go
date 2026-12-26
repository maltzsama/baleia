package metadata

import (
	"context"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
)

type fakeFunctionEngine struct {
	queryengine.Engine
	name string
	rows [][]string
}

func (e *fakeFunctionEngine) Dialect() queryengine.Dialect {
	return dialect.NewRegistry().MustGet(e.name)
}

func (e *fakeFunctionEngine) OpenSession(context.Context, queryengine.SessionSpec) (queryengine.Session, error) {
	return &fakeFunctionSession{rows: e.rows}, nil
}

type fakeFunctionSession struct{ rows [][]string }

func (s *fakeFunctionSession) Close() error { return nil }

func (s *fakeFunctionSession) Execute(_ context.Context, _ string, _ queryengine.Callbacks, sink queryengine.RecordSink) error {
	return emitStrings(sink, s.rows)
}

func TestFunctions(t *testing.T) {
	t.Parallel()
	eng := &fakeFunctionEngine{name: dialect.PostgreSQL, rows: [][]string{
		{"abs", "abs(int) → int", "absolute value", "function"},
		{"sum", "sum(x) → x", "sum", "aggregate"},
		{"", "", "", ""}, // an empty name is dropped
	}}
	refs, err := Functions(context.Background(), eng, queryengine.SessionSpec{Catalog: "catalog"})
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 {
		t.Fatalf("got %d functions, want 2", len(refs))
	}
	if refs[0].Name != "abs" || refs[0].Signature != "abs(int) → int" || refs[0].Description != "absolute value" || refs[0].Kind != "function" {
		t.Errorf("abs = %+v", refs[0])
	}
	if refs[1].Kind != "aggregate" {
		t.Errorf("sum = %+v", refs[1])
	}
}

func TestFunctions_DeduplicatesIdenticalRows(t *testing.T) {
	t.Parallel()
	// An engine can report one function per catalog or schema where it is
	// registered; exact duplicates collapse, overloads stay.
	eng := &fakeFunctionEngine{name: dialect.PostgreSQL, rows: [][]string{
		{"abs", "abs(int) → int", "absolute value", "function"},
		{"abs", "abs(int) → int", "absolute value", "function"},
		{"abs", "abs(bigint) → bigint", "absolute value", "function"},
	}}
	refs, err := Functions(context.Background(), eng, queryengine.SessionSpec{Catalog: "catalog"})
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 {
		t.Fatalf("got %d functions, want 2 (the exact duplicate collapses)", len(refs))
	}
	if refs[0].Signature == refs[1].Signature {
		t.Errorf("overloads with different signatures collapsed: %+v", refs)
	}
}

func TestFunctions_NoQuery(t *testing.T) {
	t.Parallel()
	// T-SQL has no function catalog (FunctionQuery is empty).
	refs, err := Functions(context.Background(), &fakeFunctionEngine{name: dialect.TSQL}, queryengine.SessionSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if refs != nil {
		t.Fatalf("got %v, want nil", refs)
	}
}

func TestFunctions_TypedRows(t *testing.T) {
	t.Parallel()
	for _, name := range []string{dialect.Trino, dialect.SQE} {
		eng := &fakeFunctionEngine{name: name, rows: [][]string{
			{"sum", "bigint", "integer", "aggregate", "true", ""},
			{"abs", "", "", "scalar", "true", ""},
			{"range", "", "", "scalar", "true", ""},
		}}
		refs, err := Functions(context.Background(), eng, queryengine.SessionSpec{})
		if err != nil {
			t.Fatal(err)
		}
		got := map[FunctionReference]bool{}
		for _, ref := range refs {
			got[ref] = true
		}
		for _, want := range []FunctionReference{
			{Name: "sum", Signature: "sum(integer) → bigint", Kind: "aggregate"},
			{Name: "abs", Kind: "scalar"},
			{Name: "range", Kind: "scalar"},
		} {
			if !got[want] {
				t.Errorf("%s: no %+v in %+v", name, want, refs)
			}
		}
		// Only sqe adds table functions; range stays both.
		table := FunctionReference{Name: "range", Signature: "range(start, stop[, step])", Kind: "table"}
		if got[table] != (name == dialect.SQE) || (name == dialect.Trino && len(refs) != 3) {
			t.Errorf("%s: table functions = %+v", name, refs)
		}
	}
}

func TestFunctions_TableFunctionListedByEngine(t *testing.T) {
	t.Parallel()
	eng := &fakeFunctionEngine{name: dialect.SQE, rows: [][]string{{"Table_Files", "", "", "table"}}}
	refs, err := Functions(context.Background(), eng, queryengine.SessionSpec{})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	for _, ref := range refs {
		if strings.EqualFold(ref.Name, "table_files") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("table_files listed %d times: %+v", n, refs)
	}
}
