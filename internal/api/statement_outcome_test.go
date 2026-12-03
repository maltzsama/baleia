package api

import (
	"testing"

	"github.com/maltzsama/baleia/internal/db"
)

// TestDBStatementToPublic_Outcome: the rows a write affected reach the
// statement as sent; a count of zero is shown and a missing count is not (#1293).
func TestDBStatementToPublic_Outcome(t *testing.T) {
	t.Parallel()
	i64 := func(n int64) *int64 { return &n }
	tests := []struct {
		name  string
		in    db.QueryStatement
		count *int
	}{
		{name: "many rows", in: db.QueryStatement{UpdateCount: i64(12)}, count: outcomeInt(12)},
		{name: "zero rows", in: db.QueryStatement{UpdateCount: i64(0)}, count: outcomeInt(0)},
		{name: "not reported", in: db.QueryStatement{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := dbStatementToPublic(tt.in)
			if !sameOutcomeInt(got.UpdateCount, tt.count) {
				t.Errorf("count %v, want %v", showOutcomeInt(got.UpdateCount), showOutcomeInt(tt.count))
			}
		})
	}
}

func outcomeInt(n int) *int { return &n }

func sameOutcomeInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func showOutcomeInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}
