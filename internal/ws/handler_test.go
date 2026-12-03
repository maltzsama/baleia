package ws

import "testing"

// TestStatementSnapshot_Outcome: what a statement reports about itself, the
// rows a write affected and the position of its error, rides the snapshot a
// client gets on connect (#1209, #1204).
func TestStatementSnapshot_Outcome(t *testing.T) {
	t.Parallel()
	count, line, column := int64(0), int32(2), int32(8)
	got := statementSnapshot(QuerierQueryStatement{
		Position: 1, Status: "failed", UpdateCount: &count, ErrorLine: &line, ErrorColumn: &column,
	})
	if got.UpdateCount == nil || *got.UpdateCount != 0 {
		t.Errorf("update count = %v, want 0", got.UpdateCount)
	}
	if got.ErrorLine == nil || *got.ErrorLine != 2 || got.ErrorColumn == nil || *got.ErrorColumn != 8 {
		t.Errorf("position = %v:%v, want 2:8", got.ErrorLine, got.ErrorColumn)
	}
	none := statementSnapshot(QuerierQueryStatement{Position: 1, Status: "finished"})
	if none.UpdateCount != nil || none.ErrorLine != nil || none.ErrorColumn != nil {
		t.Errorf("a statement that reported nothing carries nothing: %+v", none)
	}
}
