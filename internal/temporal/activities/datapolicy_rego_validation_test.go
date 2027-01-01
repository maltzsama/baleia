package activities

import (
	"reflect"
	"testing"
)

// TestTagDataLowercases: the data.tags the hosted Rego check reads is keyed by
// the schema and table lowercase, as Trino resolves them, so a column stored as
// "Email" matches the "email" Trino sends (ADR 0033).
func TestTagDataLowercases(t *testing.T) {
	t.Parallel()
	got := tagData("wh", "Sales", "Orders", map[string][]string{"email": {"pii"}})
	want := map[string]any{
		"wh": map[string]any{
			"sales": map[string]any{
				"orders": map[string]any{"email": []string{"pii"}},
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tagData = %#v, want %#v", got, want)
	}
}
