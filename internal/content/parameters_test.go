package content_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/maltzsama/baleia/internal/content"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryparams"
)

func str(s string) *string { return &s }

var sampleParameters = []queryparams.Definition{
	{Name: "start_date", Type: queryparams.Date, Default: str("2026-01-01")},
	{Name: "region", Type: queryparams.Text},
	{Name: "token", Type: queryparams.Text, Sensitive: true},
}

func rawParameters(t *testing.T, defs []queryparams.Definition) []byte {
	t.Helper()
	raw, err := json.Marshal(defs)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// #1216: the definitions are part of every version, and a restore brings them
// back with the SQL they belong to.
func TestParametersAreVersionedAndRestored(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	q, err := f.s.CreateSavedQuery(ctx, f.user, db.CreateSavedQueryParams{
		WorkspaceID: f.ws, SpaceID: f.space, CreatedBy: f.user, UpdatedBy: f.user,
		Name: "Orders", Slug: "orders", Sql: "SELECT :start_date, :region, :token", Parameters: rawParameters(t, sampleParameters),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Version 2 drops them with the SQL that used them.
	if _, _, err := f.s.UpdateSavedQuery(ctx, f.user, db.UpdateSavedQueryParams{
		WorkspaceID: f.ws, ID: q.ID, Name: q.Name, Sql: "SELECT 1", SpaceID: q.SpaceID, Slug: q.Slug,
		Parameters: []byte("[]"), UpdatedBy: f.user,
	}, nil); err != nil {
		t.Fatal(err)
	}

	restored, err := f.s.RestoreSavedQuery(ctx, f.user, f.ws, q.ID, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []queryparams.Definition
	if err := json.Unmarshal(restored.Parameters, &got); err != nil {
		t.Fatalf("restored parameters %q: %v", restored.Parameters, err)
	}
	if !reflect.DeepEqual(got, sampleParameters) {
		t.Fatalf("restored parameters = %+v, want %+v", got, sampleParameters)
	}
	if restored.Sql != "SELECT :start_date, :region, :token" {
		t.Fatalf("restored SQL = %q", restored.Sql)
	}
}

// A query that never had parameters keeps its versions readable and has none.
func TestQueryWithoutParametersHasNone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	q := f.create(t, "Plain", "plain")
	if string(q.Parameters) != "[]" {
		t.Fatalf("parameters = %q, want []", q.Parameters)
	}
	restored, err := f.s.RestoreSavedQuery(context.Background(), f.user, f.ws, q.ID, 1, nil, nil)
	if err != nil || string(restored.Parameters) != "[]" {
		t.Fatalf("restore = %q, %v", restored.Parameters, err)
	}
}

func TestParametersTravelInBundles(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	source := f.spaceNamed(t, "Finance", "finance")
	if _, err := f.s.CreateSavedQuery(ctx, f.user, db.CreateSavedQueryParams{
		WorkspaceID: f.ws, SpaceID: source, CreatedBy: f.user, UpdatedBy: f.user,
		Name: "Orders", Slug: "orders", Sql: "SELECT :start_date, :region, :token", Parameters: rawParameters(t, sampleParameters),
	}); err != nil {
		t.Fatal(err)
	}
	f.createIn(t, f.ws, source, "Plain", "plain", "SELECT 1")

	bundle, err := f.s.Export(ctx, f.ws, source, "dev")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range bundle.Items {
		switch item.Slug {
		case "orders":
			if !reflect.DeepEqual(item.Parameters, sampleParameters) {
				t.Fatalf("exported parameters = %+v", item.Parameters)
			}
		case "plain":
			if len(item.Parameters) != 0 {
				t.Fatalf("a query without parameters exported %+v", item.Parameters)
			}
		}
	}

	ws2 := f.workspace(t, "Other", "other")
	dest := f.spaceIn(t, ws2, "Copy", "copy")
	options := content.ImportOptions{Dialect: dialect.NewRegistry().MustGet(dialect.Trino), WorkspaceID: ws2, SpaceID: dest, Actor: f.user, Bundle: bundle, Mode: content.ImportApply}
	if _, err := f.s.Import(ctx, options); err != nil {
		t.Fatal(err)
	}
	report, err := f.s.Import(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range report.Items {
		if it.Action != content.ActionNoChanges {
			t.Fatalf("re-import: %s/%s = %s, want NO_CHANGES", it.Kind, it.Slug, it.Action)
		}
	}
	exported, err := f.s.Export(ctx, ws2, dest, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(exported.Items, bundle.Items) {
		t.Fatalf("round trip changed the items:\n%+v\n%+v", exported.Items, bundle.Items)
	}

	// A changed definition is an update with its own version.
	changed := bundle
	changed.Items = append([]content.BundleItem(nil), bundle.Items...)
	for i := range changed.Items {
		if changed.Items[i].Slug == "orders" {
			changed.Items[i].Parameters = []queryparams.Definition{{Name: "region", Type: queryparams.Text, Default: str("emea")}}
		}
	}
	options.Bundle = changed
	report, err = f.s.Import(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	updated := false
	for _, it := range report.Items {
		if it.Slug == "orders" {
			updated = it.Action == content.ActionUpdate
		}
	}
	if !updated {
		t.Fatalf("a changed definition was not an UPDATE: %+v", report.Items)
	}
}

func TestBundleRejectsInvalidParameters(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dest := f.spaceNamed(t, "Dest", "dest")
	bad := [][]queryparams.Definition{
		{{Name: "1bad", Type: queryparams.Text}},
		{{Name: "a", Type: "uuid"}},
		{{Name: "a", Type: queryparams.Text}, {Name: "a", Type: queryparams.Number}},
		{{Name: "n", Type: queryparams.Number, Default: str("abc")}},
		{{Name: "s", Type: queryparams.Text, Default: str("x"), Sensitive: true}},
	}
	for _, defs := range bad {
		bundle := content.Bundle{Format: content.BundleFormat, FormatVersion: content.BundleVersion, BaleiaVersion: "dev",
			Space: content.BundleSpace{Slug: "dest", Name: "Dest"},
			Items: []content.BundleItem{{Kind: content.KindSavedQuery, Slug: "q", Name: "Q", SQL: "SELECT 1", Parameters: defs}}}
		report, err := f.s.Import(context.Background(), content.ImportOptions{Dialect: dialect.NewRegistry().MustGet(dialect.Trino), WorkspaceID: f.ws, SpaceID: dest, Actor: f.user, Bundle: bundle, Mode: content.ImportApply})
		if !errors.Is(err, content.ErrImportFailed) || report.OK {
			t.Errorf("%+v was accepted: %v", defs, err)
		}
	}
}

// An update that names no parameters keeps what the row holds under its lock,
// not what the caller read earlier.
func TestUpdateWithoutParametersKeepsStored(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	q, err := f.s.CreateSavedQuery(ctx, f.user, db.CreateSavedQueryParams{
		WorkspaceID: f.ws, SpaceID: f.space, CreatedBy: f.user, UpdatedBy: f.user,
		Name: "Orders", Slug: "orders", Sql: "SELECT :region", Parameters: rawParameters(t, sampleParameters),
	})
	if err != nil {
		t.Fatal(err)
	}
	out, changed, err := f.s.UpdateSavedQuery(ctx, f.user, db.UpdateSavedQueryParams{
		WorkspaceID: f.ws, ID: q.ID, Name: "Orders 2", Sql: q.Sql, SpaceID: q.SpaceID, Slug: q.Slug, UpdatedBy: f.user,
	}, nil)
	if err != nil || !changed {
		t.Fatalf("update = %v, %v", changed, err)
	}
	var got []queryparams.Definition
	if err := json.Unmarshal(out.Parameters, &got); err != nil || !reflect.DeepEqual(got, sampleParameters) {
		t.Fatalf("parameters = %s, %v", out.Parameters, err)
	}
}
