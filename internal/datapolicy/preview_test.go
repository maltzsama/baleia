package datapolicy

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type conformanceCase struct {
	Identity struct {
		User           string   `json:"user"`
		ServiceAccount string   `json:"service_account"`
		Teams          []string `json:"teams"`
		Groups         []string `json:"groups"`
	} `json:"identity"`
	Table    TablePolicies     `json:"table"`
	Filter   *string           `json:"filter"`
	Masks    map[string]string `json:"masks"`
	Unmasked []string          `json:"unmasked"`
}

// TestPreviewCatalog_MatchesTheEnforcingRego runs the cases that core_test.rego
// runs against the real policy, so a preview is what the engine enforces.
func TestPreviewCatalog_MatchesTheEnforcingRego(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../deploy/opa/baleia/testdata/conformance/data.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases map[string]conformanceCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Cases) == 0 {
		t.Fatal("no conformance cases")
	}
	for name, c := range file.Cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			content := CatalogContent{Tables: map[string]map[string]*TablePolicies{"s": {"t": &c.Table}}}
			id := Identity{User: c.Identity.User, ServiceAccount: c.Identity.ServiceAccount, Teams: c.Identity.Teams, Groups: c.Identity.Groups}
			got := PreviewCatalog(content, id)
			if c.Filter == nil && len(c.Masks) == 0 {
				if len(got) != 0 {
					t.Fatalf("nothing applies, got %+v", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("tables = %+v", got)
			}
			table := got[0]
			if c.Filter == nil {
				if table.Rows != RowsUnfiltered || table.Filter != "" {
					t.Errorf("no row policy: rows %q filter %q", table.Rows, table.Filter)
				}
			} else if table.Filter != *c.Filter {
				t.Errorf("filter = %q, want %q", table.Filter, *c.Filter)
			}
			for column, want := range c.Masks {
				i := slices.IndexFunc(table.Masks, func(m MaskPreview) bool { return m.Column == column })
				if i < 0 || table.Masks[i].Expression != want {
					t.Errorf("mask of %s = %+v, want %q", column, table.Masks, want)
				}
			}
			for _, column := range c.Unmasked {
				if slices.ContainsFunc(table.Masks, func(m MaskPreview) bool { return m.Column == column }) {
					t.Errorf("%s is masked: %+v", column, table.Masks)
				}
			}
		})
	}
}

func TestPreviewCatalog_NamesWhatAppliesAndWhatIsShadowed(t *testing.T) {
	t.Parallel()
	content := CatalogContent{Tables: map[string]map[string]*TablePolicies{
		"sales": {"orders": {
			RowPolicies: []RowPolicy{
				{Name: "br", Mode: ModePermissive, To: []Subject{{Team: "br"}}, Using: "region = 'BR'"},
				{Name: "us", Mode: ModePermissive, To: []Subject{{Team: "us"}}, Using: "region = 'US'"},
				{Name: "live", Mode: ModeRestrictive, To: []Subject{{Everyone: true}}, Using: "status <> 'void'"},
			},
			ColumnMasks: map[string][]ColumnMask{"email": {
				{Name: "low", Priority: 1, To: []Subject{{Everyone: true}}, Expression: "'***'"},
				{Name: "high", Priority: 9, To: []Subject{{Team: "br"}}, Expression: "NULL"},
			}},
		}},
		"sales2": {"plain": nil},
	}}
	got := PreviewCatalog(content, Identity{Teams: []string{"br"}})
	if len(got) != 1 {
		t.Fatalf("tables = %+v", got)
	}
	table := got[0]
	if table.Schema != "sales" || table.Table != "orders" || table.Rows != RowsFiltered ||
		!slices.Equal(table.Policies, []string{"br", "live"}) {
		t.Errorf("table = %+v", table)
	}
	if len(table.Masks) != 1 || table.Masks[0].Policy != "high" || !slices.Equal(table.Masks[0].Shadowed, []string{"low"}) {
		t.Errorf("masks = %+v", table.Masks)
	}
	// Nobody in particular still meets the rules that name everyone, and a
	// table with row policies shows no rows to someone no policy grants.
	stranger := PreviewCatalog(content, Identity{})
	if len(stranger) != 1 || stranger[0].Rows != RowsNone || stranger[0].Filter != "false AND (status <> 'void')" {
		t.Errorf("stranger = %+v", stranger)
	}
}

func TestReferencedGroups(t *testing.T) {
	t.Parallel()
	content := CatalogContent{Tables: map[string]map[string]*TablePolicies{"s": {"t": {
		RowPolicies: []RowPolicy{{To: []Subject{{Group: "b"}, {Everyone: true, Except: []Subject{{Group: "a"}}}}}},
		ColumnMasks: map[string][]ColumnMask{"c": {{To: []Subject{{Group: "b"}, {Team: "x"}}}}},
	}}}}
	if got := ReferencedGroups(content); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("groups = %v", got)
	}
	if got := ReferencedGroups(CatalogContent{}); len(got) != 0 {
		t.Errorf("empty = %v", got)
	}
}

func TestPreviewCatalog_ShowsTiedMasksAsAConflict(t *testing.T) {
	t.Parallel()
	content := CatalogContent{Tables: map[string]map[string]*TablePolicies{"s": {"t": {ColumnMasks: map[string][]ColumnMask{"c": {
		{Name: "a", Priority: 5, To: []Subject{{Everyone: true}}, Expression: "'a'"},
		{Name: "b", Priority: 5, To: []Subject{{Everyone: true}}, Expression: "'b'"},
		{Name: "low", Priority: 1, To: []Subject{{Everyone: true}}, Expression: "'low'"},
	}}}}}}
	got := PreviewCatalog(content, Identity{})
	if len(got) != 1 || len(got[0].Masks) != 1 {
		t.Fatalf("preview = %+v", got)
	}
	mask := got[0].Masks[0]
	if !mask.Conflict || mask.Expression != "" || mask.Policy != "a" || !slices.Equal(mask.Shadowed, []string{"b", "low"}) {
		t.Errorf("mask = %+v", mask)
	}
}

func TestPreviewCatalog_OrdersSchemaAndTableApart(t *testing.T) {
	t.Parallel()
	deny := &TablePolicies{RowPolicies: []RowPolicy{{Name: "p", Mode: ModePermissive, To: []Subject{{Team: "x"}}, Using: "true"}}}
	content := CatalogContent{Tables: map[string]map[string]*TablePolicies{"a.b": {"c": deny}, "a": {"b.c": deny}}}
	for range 20 {
		got := PreviewCatalog(content, Identity{})
		if len(got) != 2 || got[0].Schema != "a" || got[1].Schema != "a.b" {
			t.Fatalf("order = %+v", got)
		}
	}
}
