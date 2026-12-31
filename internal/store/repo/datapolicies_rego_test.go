package repo

import (
	"context"
	"errors"
	"testing"

	"github.com/maltzsama/baleia/internal/datapolicy"
)

func TestDataPolicies_RegoDraft(t *testing.T) {
	t.Parallel()
	_, r, catalogID, author := dataPolicyFixture(t)
	ctx := context.Background()
	if _, err := r.GetRego(ctx, catalogID); !errors.Is(err, datapolicy.ErrNotFound) {
		t.Fatalf("GetRego before save = %v, want ErrNotFound", err)
	}
	draft := datapolicy.RegoDraft{
		CatalogID: catalogID, Package: "catalogs.lake", Policy: "package catalogs.lake\n", Tests: "package catalogs.lake\n",
		TestUser: "u_test", ProtectedSchema: "sales", ProtectedTable: "orders", UpdatedBy: author,
	}
	saved, err := r.SaveRego(ctx, draft)
	if err != nil {
		t.Fatalf("SaveRego: %v", err)
	}
	if saved.Version != 1 || saved.Validation != datapolicy.ValidationPending || len(saved.Errors) != 0 {
		t.Fatalf("saved = %+v, want version 1 pending", saved)
	}
	if _, err := r.SaveRego(ctx, draft); !errors.Is(err, datapolicy.ErrVersionConflict) {
		t.Fatalf("stale save = %v, want ErrVersionConflict", err)
	}
	if err := r.RecordRegoValidation(ctx, catalogID, 1, datapolicy.ValidationInvalid,
		[]datapolicy.RegoError{{File: "policy.rego", Line: 2, Message: "bad"}}, true, saved.Generation); err != nil {
		t.Fatal(err)
	}
	got, err := r.GetRego(ctx, catalogID)
	if err != nil || got.Validation != datapolicy.ValidationInvalid || len(got.Errors) != 1 || got.Errors[0].Line != 2 {
		t.Fatalf("after validation = %+v, %v", got, err)
	}
	draft.Version = 1
	draft.Policy = "package catalogs.lake\n# changed\n"
	next, err := r.SaveRego(ctx, draft)
	if err != nil || next.Version != 2 || next.Validation != datapolicy.ValidationPending || len(next.Errors) != 0 {
		t.Fatalf("second save = %+v, %v", next, err)
	}
	// A late result for version 1 must not overwrite version 2.
	if err := r.RecordRegoValidation(ctx, catalogID, 1, datapolicy.ValidationValid, nil, false, saved.Generation); err != nil {
		t.Fatal(err)
	}
	got, _ = r.GetRego(ctx, catalogID)
	if got.Validation != datapolicy.ValidationPending {
		t.Fatalf("validation after a stale result = %q, want pending", got.Validation)
	}

	// A result for a draft that was deleted and re-saved at the same version
	// must not attach to the replacement draft.
	if err := r.DeleteRego(ctx, catalogID); err != nil {
		t.Fatal(err)
	}
	replacement, err := r.SaveRego(ctx, datapolicy.RegoDraft{
		CatalogID: catalogID, Package: "catalogs.lake", Policy: "package catalogs.lake\n", Tests: "package catalogs.lake\n",
		TestUser: "u_test", ProtectedSchema: "sales", ProtectedTable: "orders", UpdatedBy: author,
	})
	if err != nil || replacement.Version != 1 || replacement.Generation == saved.Generation {
		t.Fatalf("replacement save = %+v, %v; want a new generation", replacement, err)
	}
	if err := r.RecordRegoValidation(ctx, catalogID, 1, datapolicy.ValidationValid, nil, true, saved.Generation); err != nil {
		t.Fatal(err)
	}
	if got, _ = r.GetRego(ctx, catalogID); got.Validation != datapolicy.ValidationPending {
		t.Fatalf("validation after a deleted draft's result = %q, want pending", got.Validation)
	}

	if _, err := r.Create(ctx, rowFilter(catalogID, author, "eu")); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteByCatalog(ctx, catalogID); err != nil {
		t.Fatal(err)
	}
	if list, err := r.ListByCatalog(ctx, catalogID); err != nil || len(list) != 0 {
		t.Fatalf("form policies after DeleteByCatalog = %d, %v; want 0", len(list), err)
	}
}
