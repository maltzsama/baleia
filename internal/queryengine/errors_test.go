package queryengine

import (
	"fmt"
	"testing"
)

func TestLineColumn(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		sql    string
		offset int
		line   int
		column int
		ok     bool
	}{
		{"first character", "SELECT 1", 1, 1, 1, true},
		{"later on the first line", "SELECT 1", 8, 1, 8, true},
		{"start of the second line", "SELECT a,\n  b FROM t", 11, 2, 1, true},
		{"inside the second line", "SELECT a,\n  b FROM t", 13, 2, 3, true},
		{"counts characters, not bytes", "SELECT 'é', x", 12, 1, 12, true},
		{"just past the end", "SELECT", 7, 1, 7, true},
		{"beyond the end", "SELECT", 8, 0, 0, false},
		{"zero", "SELECT", 0, 0, 0, false},
		{"negative", "SELECT", -3, 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			line, column, ok := LineColumn(tt.sql, tt.offset)
			if ok != tt.ok || line != tt.line || column != tt.column {
				t.Errorf("LineColumn(%q, %d) = %d:%d ok=%v, want %d:%d ok=%v",
					tt.sql, tt.offset, line, column, ok, tt.line, tt.column, tt.ok)
			}
		})
	}
}

func TestPositionOf(t *testing.T) {
	t.Parallel()
	wrapped := fmt.Errorf("run: %w", NewError(CodeSyntax, "trino", "SYNTAX_ERROR", "m").WithPosition(3, 5))
	if line, column, ok := PositionOf(wrapped); !ok || line != 3 || column != 5 {
		t.Errorf("wrapped position = %d:%d ok=%v, want 3:5", line, column, ok)
	}
	// Half a position is none: it would mark the wrong place.
	for _, e := range []*Error{
		NewError(CodeSyntax, "trino", "", "m"),
		NewError(CodeSyntax, "trino", "", "m").WithPosition(2, 0),
		NewError(CodeSyntax, "trino", "", "m").WithPosition(0, 4),
	} {
		if _, _, ok := PositionOf(e); ok {
			t.Errorf("%+v must have no position", e)
		}
	}
	if _, _, ok := PositionOf(fmt.Errorf("plain")); ok {
		t.Error("a plain error has no position")
	}
}
