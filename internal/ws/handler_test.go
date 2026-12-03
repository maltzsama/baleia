package ws

import "testing"

// TestStatementSnapshot_Outcome: the rows a write affected ride the snapshot a
// client gets on connect (#1293).
func TestStatementSnapshot_Outcome(t *testing.T) {
	t.Parallel()
	count := int64(0)
	got := statementSnapshot(QuerierQueryStatement{
		Position: 1, Status: "finished", UpdateCount: &count,
	})
	if got.UpdateCount == nil || *got.UpdateCount != 0 {
		t.Errorf("update count = %v, want 0", got.UpdateCount)
	}
	none := statementSnapshot(QuerierQueryStatement{Position: 1, Status: "finished"})
	if none.UpdateCount != nil {
		t.Errorf("a statement that reported no count carries none: %+v", none)
	}
}
