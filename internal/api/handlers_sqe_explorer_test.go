package api

import (
	"context"
	"errors"
	"testing"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/execscope"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/store/model"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// A workspace granted sales, and not ops, browses sales only, and SHOW cannot
// reach the other catalog of the engine.
func TestSQEExplorer_OnlyGrantedCatalogs(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	f.stub.set(false, "wh_sales", "wh_ops")
	if err := f.gdb.Where("catalog_id = ?", f.ops.String()).Delete(&model.WorkspaceCatalogGrant{}).Error; err != nil {
		t.Fatal(err)
	}
	workspace := openapi_types.UUID(f.workspace.Bytes)

	resp, err := f.h.ListMetadataCatalogs(f.admin, ListMetadataCatalogsRequestObject{Id: workspace})
	listed, ok := resp.(ListMetadataCatalogs200JSONResponse)
	if err != nil || !ok || len(listed) != 1 || listed[0].Id != f.sales {
		t.Fatalf("explorer catalogs = %#v, %v; want sales only", resp, err)
	}
	tables, err := f.h.ListMetadataTables(f.admin, ListMetadataTablesRequestObject{Id: workspace, CatalogId: f.ops})
	if _, ok := tables.(ListMetadataTables404JSONResponse); err != nil || !ok {
		t.Errorf("tables of a catalog without a grant = %#v, %v", tables, err)
	}

	ctx := context.Background()
	engineID := db.UUID{Bytes: f.engine, Valid: true}
	engine, err := f.h.CatalogHandlers.engines.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := engine.OpenSession(ctx, queryengine.SessionSpec{
		Identity:              queryengine.Identity{UserID: "a", Principal: idString(f.owner)},
		AllowedCatalogsSource: execscope.For(f.q, f.workspace, engineID),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	before := f.stub.statements.Load()
	var refused *queryengine.Error
	err = sess.Execute(ctx, "SHOW SCHEMAS IN wh_ops", queryengine.Callbacks{}, discardRows{})
	if !errors.As(err, &refused) || refused.Code != queryengine.CodeNotFound || f.stub.statements.Load() != before {
		t.Errorf("SHOW SCHEMAS of another catalog = %v, %d statements sent", err, f.stub.statements.Load()-before)
	}
	// The stub answers no rows; what matters is that the statement reached it.
	_ = sess.Execute(ctx, "SHOW SCHEMAS IN wh_sales", queryengine.Callbacks{}, discardRows{})
	if f.stub.statements.Load() != before+1 {
		t.Error("SHOW SCHEMAS of the granted catalog was not sent")
	}
}
