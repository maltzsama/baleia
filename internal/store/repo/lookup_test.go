package repo

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/lookup"
)

func lookupNames(rows []lookup.Row) string {
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Name
	}
	return strings.Join(names, ",")
}

// TestLookupRows: every kind is found by name, in name order, one page at a
// time, and ids resolve to the rows that exist, on every backend (#1257).
func TestLookupRows(t *testing.T) {
	t.Parallel()
	f := newWorkbenchFixture(t)
	ctx := context.Background()

	if _, err := f.r.CreateAgent(ctx, db.CreateAgentParams{OwnerID: f.ownerID(), Kind: "external", Name: "Reporter bot", Description: "d"}); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	saved, err := f.r.CreateSavedQuery(ctx, db.CreateSavedQueryParams{
		WorkspaceID: f.wsID(), SpaceID: f.spaceID(), CreatedBy: f.ownerID(), UpdatedBy: f.ownerID(),
		Name: "Monthly revenue", Slug: "monthly_revenue", Sql: "select 1",
	})
	if err != nil {
		t.Fatalf("CreateSavedQuery: %v", err)
	}

	tests := []struct {
		name       string
		kind       lookup.Kind
		text       string
		wantName   string
		wantDetail string
	}{
		{"workspace by name", lookup.KindWorkspace, "WORKB", "Workbench", "shared"},
		{"team by name", lookup.KindTeam, "workbench", "workbench", ""},
		{"user by e-mail", lookup.KindUser, "WORKBENCH-OWNER", "workbench-owner@example.test", "workbench-owner@example.test"},
		{"agent by name", lookup.KindAgent, "reporter", "Reporter bot", "external"},
		{"engine by name", lookup.KindEngine, "trin", "trino", "trino"},
		{"saved query by slug, with its workspace", lookup.KindSavedQuery, "monthly_rev", "Monthly revenue", "Workbench"},
		{"saved query by name", lookup.KindSavedQuery, "REVENUE", "Monthly revenue", "Workbench"},
	}
	// No subtests: this test holds a database slot until it ends, and parallel
	// subtests would wait for a parallel slot that tests waiting for a database
	// slot never give back.
	for _, tt := range tests {
		rows, err := f.r.LookupRows(ctx, lookup.Query{Kind: tt.kind, Text: tt.text, Limit: 10})
		if err != nil {
			t.Fatalf("%s: LookupRows: %v", tt.name, err)
		}
		if len(rows) != 1 || rows[0].Name != tt.wantName || rows[0].Detail != tt.wantDetail {
			t.Errorf("%s: LookupRows(%s, %q) = %+v, want %q with detail %q", tt.name, tt.kind, tt.text, rows, tt.wantName, tt.wantDetail)
		}
	}

	// "_" and "%" are the text searched for, not wildcards: "paged_" must not
	// find "pagedX", and an exclamation mark is the escape character itself.
	for _, name := range []string{"wild_card", "wildXcard", "100% sure", "100 sure", "hey!"} {
		if _, err := f.r.CreateTeam(ctx, db.CreateTeamParams{Name: name, CreatedBy: f.ownerID()}); err != nil {
			t.Fatalf("CreateTeam(%s): %v", name, err)
		}
	}
	for text, want := range map[string]string{"wild_": "wild_card", "100%": "100% sure", "!": "hey!", "ild_c": "wild_card"} {
		rows, err := f.r.LookupRows(ctx, lookup.Query{Kind: lookup.KindTeam, Text: text, Limit: 10})
		if err != nil {
			t.Fatalf("LookupRows(%q): %v", text, err)
		}
		if lookupNames(rows) != want {
			t.Errorf("LookupRows(%q) = %s, want %s", text, lookupNames(rows), want)
		}
	}

	// Text that nothing has finds nothing.
	if rows, err := f.r.LookupRows(ctx, lookup.Query{Kind: lookup.KindTeam, Text: "no such team", Limit: 10}); err != nil || len(rows) != 0 {
		t.Errorf("LookupRows(no such team) = %v, %v; want none", rows, err)
	}

	// Ids return the rows that exist and leave out the rest.
	rows, err := f.r.LookupRows(ctx, lookup.Query{
		Kind: lookup.KindSavedQuery, IDs: []string{UUIDString(saved.ID), NewUUID()}, Limit: 2,
	})
	if err != nil {
		t.Fatalf("LookupRows by ids: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != UUIDString(saved.ID) || rows[0].Name != "Monthly revenue" {
		t.Errorf("LookupRows by ids = %+v, want only the saved query", rows)
	}

	// A kind it does not know is refused.
	if _, err := f.r.LookupRows(ctx, lookup.Query{Kind: "catalog", Limit: 1}); err == nil {
		t.Error("LookupRows(catalog) returned no error")
	}
}

// TestLookupRowsPages walks teams in name order through the keyset, a name that
// two teams share included, without a gap or a repeat.
func TestLookupRowsPages(t *testing.T) {
	t.Parallel()
	f := newWorkbenchFixture(t)
	ctx := context.Background()
	teams := NewTeams(f.gdb)

	// "paged-b" twice: the page boundary falls between two rows of one name.
	for _, name := range []string{"paged-c", "paged-a", "paged-b", "paged-b", "paged-d"} {
		if _, err := teams.CreateTeam(ctx, db.CreateTeamParams{Name: name, CreatedBy: f.ownerID()}); err != nil {
			t.Fatalf("CreateTeam(%s): %v", name, err)
		}
	}

	svc := lookup.New(f.r)
	var seen []lookup.Row
	cursor := ""
	for i := 0; ; i++ {
		page, err := svc.Search(ctx, lookup.KindTeam, "paged-", cursor, 2)
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		seen = append(seen, page.Items...)
		if page.NextCursor == "" {
			break
		}
		if i > 5 {
			t.Fatal("paging does not end")
		}
		cursor = page.NextCursor
	}

	if got, want := lookupNames(seen), "paged-a,paged-b,paged-b,paged-c,paged-d"; got != want {
		t.Fatalf("walked %s, want %s", got, want)
	}
	ids := map[string]bool{}
	for _, row := range seen {
		if ids[row.ID] {
			t.Fatalf("%s came twice", fmt.Sprint(row))
		}
		ids[row.ID] = true
	}
}
