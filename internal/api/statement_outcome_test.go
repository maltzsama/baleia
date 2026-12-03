package api

import (
	"testing"

	"github.com/maltzsama/baleia/internal/db"
)

// TestDBStatementToPublic_Outcome: the rows a write affected and the position
// of an engine error reach the statement as sent; a count of zero is shown and
// a missing count is not; half a position is no position (#1209, #1204).
func TestDBStatementToPublic_Outcome(t *testing.T) {
	t.Parallel()
	i64 := func(n int64) *int64 { return &n }
	i32 := func(n int32) *int32 { return &n }
	tests := []struct {
		name         string
		in           db.QueryStatement
		count        *int
		line, column *int
	}{
		{name: "many rows", in: db.QueryStatement{UpdateCount: i64(12)}, count: outcomeInt(12)},
		{name: "zero rows", in: db.QueryStatement{UpdateCount: i64(0)}, count: outcomeInt(0)},
		{name: "not reported", in: db.QueryStatement{}},
		{name: "a position", in: db.QueryStatement{ErrorLine: i32(2), ErrorColumn: i32(8)}, line: outcomeInt(2), column: outcomeInt(8)},
		{name: "a line alone", in: db.QueryStatement{ErrorLine: i32(2)}},
		{name: "a column alone", in: db.QueryStatement{ErrorColumn: i32(8)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := dbStatementToPublic(tt.in)
			if !sameOutcomeInt(got.UpdateCount, tt.count) || !sameOutcomeInt(got.ErrorLine, tt.line) || !sameOutcomeInt(got.ErrorColumn, tt.column) {
				t.Errorf("count %v line %v column %v, want %v %v %v",
					showOutcomeInt(got.UpdateCount), showOutcomeInt(got.ErrorLine), showOutcomeInt(got.ErrorColumn),
					showOutcomeInt(tt.count), showOutcomeInt(tt.line), showOutcomeInt(tt.column))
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
