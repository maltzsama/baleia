package datapolicy_test

import (
	"encoding/json"
	"testing"

	"github.com/maltzsama/baleia/internal/datapolicy"
)

const effectCatalogID = "c0000000-0000-0000-0000-000000000001"

// effectContent is one catalog with a team row filter on sales.orders and a
// mask on its e-mail for everyone but auditors; ana is in the team.
func effectContent() datapolicy.Content {
	team := []datapolicy.Subject{{Team: "t1"}}
	return datapolicy.Content{
		Catalogs: map[string]datapolicy.CatalogContent{effectCatalogID: {
			Names: []string{"lake"},
			Tables: map[string]map[string]*datapolicy.TablePolicies{"sales": {"orders": {
				RowPolicies: []datapolicy.RowPolicy{
					{Name: "a", Mode: datapolicy.ModePermissive, To: team, Using: "region = 'EU'"},
					{Name: "b", Mode: datapolicy.ModePermissive, To: team, Using: "region = 'UK'"},
				},
				ColumnMasks: map[string][]datapolicy.ColumnMask{"email": {{
					Name: "hide", Priority: 1, Expression: "NULL",
					To: []datapolicy.Subject{{Everyone: true, Except: []datapolicy.Subject{{Group: "auditors"}}}},
				}}},
			}}},
		}},
		Subjects: map[string]datapolicy.SubjectEntry{
			"ana": {User: "u1", Teams: []string{"t1"}, Groups: []string{}},
			"bob": {User: "u2", Teams: []string{}, Groups: []string{"auditors"}},
		},
	}
}

func effectOf(t *testing.T, c datapolicy.Content, identity string, catalogs []string) string {
	t.Helper()
	got, err := datapolicy.Effect(c, identity, catalogs)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestEffect(t *testing.T) {
	t.Parallel()
	base := effectOf(t, effectContent(), "ana", nil)
	if len(base) != 64 {
		t.Fatalf("effect = %q, want a SHA-256", base)
	}

	// A re-issue stores the same content; reading it back keeps the effect.
	raw, err := json.Marshal(effectContent())
	if err != nil {
		t.Fatal(err)
	}
	var again datapolicy.Content
	if err := json.Unmarshal(raw, &again); err != nil {
		t.Fatal(err)
	}

	table := func(c datapolicy.Content) *datapolicy.TablePolicies {
		return c.Catalogs[effectCatalogID].Tables["sales"]["orders"]
	}
	for _, tc := range []struct {
		name   string
		change func(c *datapolicy.Content)
		same   bool
	}{
		{"re-issued", func(c *datapolicy.Content) { *c = again }, true},
		{"someone else's team changed", func(c *datapolicy.Content) {
			c.Subjects["bob"] = datapolicy.SubjectEntry{User: "u2", Teams: []string{"t9"}, Groups: []string{"auditors"}}
		}, true},
		{"policies renamed", func(c *datapolicy.Content) {
			rows := table(*c).RowPolicies
			rows[0].Name, rows[1].Name = "z", "a"
			table(*c).RowPolicies[0], table(*c).RowPolicies[1] = rows[1], rows[0]
		}, true},
		{"own team change that matches nothing new", func(c *datapolicy.Content) {
			c.Subjects["ana"] = datapolicy.SubjectEntry{User: "u1", Teams: []string{"t1", "t9"}, Groups: []string{}}
		}, true},
		{"left the filtered team", func(c *datapolicy.Content) {
			c.Subjects["ana"] = datapolicy.SubjectEntry{User: "u1", Teams: []string{}, Groups: []string{}}
		}, false},
		{"joined the unmasked group", func(c *datapolicy.Content) {
			c.Subjects["ana"] = datapolicy.SubjectEntry{User: "u1", Teams: []string{"t1"}, Groups: []string{"auditors"}}
		}, false},
		{"changed expression", func(c *datapolicy.Content) { table(*c).RowPolicies[0].Using = "region = 'US'" }, false},
		{"permissive made restrictive", func(c *datapolicy.Content) { table(*c).RowPolicies[0].Mode = datapolicy.ModeRestrictive }, false},
		{"changed mask", func(c *datapolicy.Content) { table(*c).ColumnMasks["email"][0].Expression = "'x'" }, false},
		{"new mask", func(c *datapolicy.Content) {
			table(*c).ColumnMasks["name"] = table(*c).ColumnMasks["email"]
		}, false},
		{"new filtered table", func(c *datapolicy.Content) {
			c.Catalogs[effectCatalogID].Tables["sales"]["refunds"] = table(*c)
		}, false},
	} {
		c := effectContent()
		tc.change(&c)
		if got := effectOf(t, c, "ana", nil); (got == base) != tc.same {
			t.Errorf("%s: effect kept = %v, want %v", tc.name, got == base, tc.same)
		}
	}
}

// regoEffectContent is one catalog governed by hosted Rego, with two subjects.
func regoEffectContent() datapolicy.Content {
	return datapolicy.Content{
		Catalogs: map[string]datapolicy.CatalogContent{effectCatalogID: {
			Names: []string{"lake"},
			Rego:  &datapolicy.CatalogRego{Package: "catalogs.lake", Policy: "package catalogs.lake\n", Allow: true},
		}},
		Subjects: map[string]datapolicy.SubjectEntry{
			"ana": {User: "u1", Teams: []string{"t1"}, Groups: []string{}},
			"bob": {User: "u2", Teams: []string{}, Groups: []string{}},
		},
	}
}

func TestEffectRego(t *testing.T) {
	t.Parallel()
	base := effectOf(t, regoEffectContent(), "ana", nil)
	if base == "" {
		t.Fatalf("a hosted Rego catalog has no effect")
	}
	// The runner's own teams and groups are part of the effect: leaving a team
	// changes it, while an unrelated user's change does not.
	anaChanged := regoEffectContent()
	anaChanged.Subjects["ana"] = datapolicy.SubjectEntry{User: "u1", Teams: []string{}, Groups: []string{}}
	if got := effectOf(t, anaChanged, "ana", nil); got == base {
		t.Errorf("the runner's team change kept the effect")
	}
	bobChanged := regoEffectContent()
	bobChanged.Subjects["bob"] = datapolicy.SubjectEntry{User: "u2", Teams: []string{"t9"}, Groups: []string{}}
	if got := effectOf(t, bobChanged, "ana", nil); got != base {
		t.Errorf("an unrelated user's change altered the effect")
	}
	// A tag change alters the effect: the Rego reads data.tags, and a stored
	// result read before the tag must not outlive the mask it now carries.
	tagged := regoEffectContent()
	tagged.Tags = map[string]map[string]map[string]map[string][]string{
		"lake": {"sales": {"orders": {"email": {"pii"}}}},
	}
	if got := effectOf(t, tagged, "ana", nil); got == base {
		t.Errorf("a tag change kept the effect")
	}
}

func TestEffectScope(t *testing.T) {
	t.Parallel()
	c := effectContent()
	// An identity Baleia does not know matches only "everyone".
	if got := effectOf(t, c, "stranger", nil); got == "" || got == effectOf(t, c, "ana", nil) {
		t.Errorf("a stranger's effect = %q, want the everyone mask only", got)
	}
	// Nothing applies: no policies, or only policies of other catalogs.
	if got := effectOf(t, datapolicy.Content{}, "ana", nil); got != "" {
		t.Errorf("no policies: effect = %q", got)
	}
	if got := effectOf(t, c, "ana", []string{"other"}); got != "" {
		t.Errorf("another catalog: effect = %q", got)
	}
	if got := effectOf(t, c, "ana", []string{effectCatalogID}); got != effectOf(t, c, "ana", nil) {
		t.Errorf("the only catalog: effect = %q", got)
	}
	// Default deny is an effect: a table with a row policy that grants the
	// identity nothing hides every row.
	table := c.Catalogs[effectCatalogID].Tables["sales"]["orders"]
	table.ColumnMasks = nil
	if got := effectOf(t, c, "bob", nil); got == "" {
		t.Error("default deny: effect is empty")
	}
}
