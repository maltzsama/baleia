package engines

import (
	"slices"
	"testing"

	"github.com/maltzsama/baleia/internal/dialect"
)

func TestNewRegistry_ListsEveryKind(t *testing.T) {
	t.Parallel()
	r, err := NewRegistry(Options{Dialects: dialect.NewRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{"clickhouse", "flightsql", "mariadb", "mysql", "oracle", "postgresql", "sqlite", "sqlserver", "trino"}
	if got := r.Kinds(); !slices.Equal(got, expected) {
		t.Fatalf("kinds = %v, want %v", got, expected)
	}
}

func TestNewRegistry_SQE(t *testing.T) {
	t.Parallel()
	for _, include := range []bool{false, true} {
		r, err := NewRegistry(Options{Dialects: dialect.NewRegistry(), IncludeSQE: include})
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Has("sqe"); got != include {
			t.Errorf("IncludeSQE %v: Has(sqe) = %v", include, got)
		}
	}
}

func TestNewRegistry_RequiresDialects(t *testing.T) {
	t.Parallel()
	if _, err := NewRegistry(Options{}); err == nil {
		t.Fatal("NewRegistry without dialects returned no error")
	}
}
