package api

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

func favoriteList(ctx context.Context, t *testing.T, f *metaFixture) []Favorite {
	t.Helper()
	r, err := f.h.ListFavorites(ctx, ListFavoritesRequestObject{Id: f.ws})
	if err != nil {
		t.Fatal(err)
	}
	ok, isOK := r.(ListFavorites200JSONResponse)
	if !isOK {
		t.Fatalf("list favorites = %T", r)
	}
	return ok.Data
}

func addFavorite(ctx context.Context, f *metaFixture, kind FavoriteKind, id openapi_types.UUID) (AddFavoriteResponseObject, error) {
	return f.h.AddFavorite(ctx, AddFavoriteRequestObject{Id: f.ws, Kind: kind, ResourceId: id})
}

func TestFavorites_AddListRemove(t *testing.T) {
	t.Parallel()
	f := newMetaFixture(t)
	ctx := f.as(f.owner)
	created, err := f.h.CreateSavedQuery(ctx, CreateSavedQueryRequestObject{
		Id: f.ws, Body: &CreateSavedQueryRequest{Name: "Revenue", Sql: "SELECT 1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	query := created.(CreateSavedQuery201JSONResponse)

	if r, err := addFavorite(ctx, f, FavoriteKindSavedQuery, query.Id); err != nil {
		t.Fatal(err)
	} else if got, ok := r.(AddFavorite200JSONResponse); !ok || got.Name != "Revenue" || got.SpaceId == nil {
		t.Fatalf("add query = %#v", r)
	}
	if r, err := addFavorite(ctx, f, FavoriteKindTable, f.orders); err != nil {
		t.Fatal(err)
	} else if got, ok := r.(AddFavorite200JSONResponse); !ok || got.Name != "orders" || got.CatalogId == nil || *got.CatalogId != f.lake || len(*got.Namespace) != 1 {
		t.Fatalf("add table = %#v", r)
	}
	// Marking again is not an error and does not duplicate.
	if _, err := addFavorite(ctx, f, FavoriteKindTable, f.orders); err != nil {
		t.Fatal(err)
	}

	got := favoriteList(ctx, t, f)
	if len(got) != 2 || got[0].Kind != FavoriteKindTable || got[0].Name != "orders" || got[1].Name != "Revenue" {
		t.Fatalf("list = %+v", got)
	}

	for range 2 { // removing twice is the same as removing once
		r, err := f.h.RemoveFavorite(ctx, RemoveFavoriteRequestObject{Id: f.ws, Kind: FavoriteKindTable, ResourceId: f.orders})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := r.(RemoveFavorite204Response); !ok {
			t.Fatalf("remove = %T", r)
		}
	}
	if got := favoriteList(ctx, t, f); len(got) != 1 || got[0].Name != "Revenue" {
		t.Fatalf("after remove = %+v", got)
	}
}

// What a person can no longer see is not named: a deleted query, a dropped table
// and a table whose catalog is not granted all answer like an item that never was.
func TestFavorites_NeverDiscloseWhatIsGoneOrHidden(t *testing.T) {
	t.Parallel()
	f := newMetaFixture(t)
	ctx := f.as(f.owner)
	created, err := f.h.CreateSavedQuery(ctx, CreateSavedQueryRequestObject{
		Id: f.ws, Body: &CreateSavedQueryRequest{Name: "Secret plan", Sql: "SELECT 1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	query := created.(CreateSavedQuery201JSONResponse)
	if _, err := addFavorite(ctx, f, FavoriteKindSavedQuery, query.Id); err != nil {
		t.Fatal(err)
	}
	if _, err := addFavorite(ctx, f, FavoriteKindTable, f.orders); err != nil {
		t.Fatal(err)
	}

	// Refused with one answer, whichever the reason.
	for name, id := range map[string]openapi_types.UUID{
		"a catalog that is not granted": f.otherTable,
		"a table the source dropped":    f.removed,
		"nothing at all":                openapi_types.UUID(uuid.New()),
	} {
		r, err := addFavorite(ctx, f, FavoriteKindTable, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := r.(AddFavorite404JSONResponse); !ok {
			t.Errorf("%s: %T", name, r)
		}
	}
	if r, _ := addFavorite(ctx, f, FavoriteKindSavedQuery, openapi_types.UUID(uuid.New())); r == nil {
		t.Fatal("no answer")
	} else if _, ok := r.(AddFavorite404JSONResponse); !ok {
		t.Errorf("an unknown query: %T", r)
	}

	// A row that points at a hidden table (stored before access changed) stays
	// out of the list and its name is never read.
	user, _ := uuidFromString(f.owner)
	ws := db.UUID{Bytes: f.ws, Valid: true}
	if _, err := f.h.favorites.MarkFavorite(context.Background(), user, ws, "table", db.UUID{Bytes: f.otherTable, Valid: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := favoriteList(ctx, t, f); len(got) != 2 {
		t.Fatalf("hidden table listed: %+v", got)
	}

	// Deleting the query and dropping the table removes them from the list.
	if _, err := f.h.DeleteSavedQuery(ctx, DeleteSavedQueryRequestObject{Id: f.ws, QueryId: query.Id}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := f.gdb.Model(&model.MetadataTable{}).Where("id = ?", f.orders.String()).Update("removed_at", now).Error; err != nil {
		t.Fatal(err)
	}
	if got := favoriteList(ctx, t, f); len(got) != 0 {
		t.Fatalf("gone items listed: %+v", got)
	}
}

func TestFavorites_AreTheCallersOwnAndOfOneWorkspace(t *testing.T) {
	t.Parallel()
	f := newMetaFixture(t)
	owner := f.as(f.owner)
	if _, err := addFavorite(owner, f, FavoriteKindTable, f.orders); err != nil {
		t.Fatal(err)
	}

	// Not a member: the workspace itself is not found, for every operation.
	stranger := f.as(f.stranger)
	if r, _ := f.h.ListFavorites(stranger, ListFavoritesRequestObject{Id: f.ws}); r == nil {
		t.Fatal("no answer")
	} else if _, ok := r.(ListFavorites404JSONResponse); !ok {
		t.Errorf("list: %T", r)
	}
	if r, _ := addFavorite(stranger, f, FavoriteKindTable, f.orders); r == nil {
		t.Fatal("no answer")
	} else if _, ok := r.(AddFavorite404JSONResponse); !ok {
		t.Errorf("add: %T", r)
	}
	if r, _ := f.h.RemoveFavorite(stranger, RemoveFavoriteRequestObject{Id: f.ws, Kind: FavoriteKindTable, ResourceId: f.orders}); r == nil {
		t.Fatal("no answer")
	} else if _, ok := r.(RemoveFavorite404JSONResponse); !ok {
		t.Errorf("remove: %T", r)
	}

	// A member who shares the workspace has favorites of their own.
	member := model.WorkspaceMember{WorkspaceID: model.UUID(f.ws.String()), UserID: model.UUID(f.stranger), Role: "viewer", Source: "manual"}
	if err := f.gdb.Create(&member).Error; err != nil {
		t.Fatal(err)
	}
	if got := favoriteList(stranger, t, f); len(got) != 0 {
		t.Fatalf("someone else's favorites: %+v", got)
	}
	if got := favoriteList(owner, t, f); len(got) != 1 {
		t.Fatalf("owner's favorites: %+v", got)
	}
	// Removing is of the caller's own mark only.
	if _, err := f.h.RemoveFavorite(stranger, RemoveFavoriteRequestObject{Id: f.ws, Kind: FavoriteKindTable, ResourceId: f.orders}); err != nil {
		t.Fatal(err)
	}
	if got := favoriteList(owner, t, f); len(got) != 1 {
		t.Fatalf("the owner lost a favorite to someone else: %+v", got)
	}
}

func TestFavorites_AreLimited(t *testing.T) {
	t.Parallel()
	f := newMetaFixture(t)
	ctx := f.as(f.owner)
	for i := range repo.MaxFavorites {
		created, err := f.h.CreateSavedQuery(ctx, CreateSavedQueryRequestObject{
			Id: f.ws, Body: &CreateSavedQueryRequest{Name: fmt.Sprintf("q%03d", i), Sql: "SELECT 1"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if r, err := addFavorite(ctx, f, FavoriteKindSavedQuery, created.(CreateSavedQuery201JSONResponse).Id); err != nil {
			t.Fatal(err)
		} else if _, ok := r.(AddFavorite200JSONResponse); !ok {
			t.Fatalf("favorite %d = %#v", i, r)
		}
	}
	r, err := addFavorite(ctx, f, FavoriteKindTable, f.orders)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := r.(AddFavorite422JSONResponse); !ok || got.Code != ErrorCodeResourceExhausted {
		t.Fatalf("beyond the limit = %#v", r)
	}
}

func TestFavorites_GoneItemsDoNotHoldSlots(t *testing.T) {
	t.Parallel()
	f := newMetaFixture(t)
	ctx := f.as(f.owner)
	user, _ := uuidFromString(f.owner)
	ws := db.UUID{Bytes: f.ws, Valid: true}
	// A full list of items that no longer exist: nothing lists them, so only
	// adding another can free their slots.
	for range repo.MaxFavorites {
		if _, err := f.h.favorites.MarkFavorite(context.Background(), user, ws, "table", repo.PGUUID(uuid.NewString()), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	r, err := addFavorite(ctx, f, FavoriteKindTable, f.orders)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.(AddFavorite200JSONResponse); !ok {
		t.Fatalf("add after the gone ones = %#v", r)
	}
	if got := favoriteList(ctx, t, f); len(got) != 1 || got[0].Name != "orders" {
		t.Fatalf("list = %#v", got)
	}
	rows, err := f.h.favorites.FavoritesOf(context.Background(), user, ws)
	if err != nil || len(rows) != 1 {
		t.Fatalf("stored = %v, %v", len(rows), err)
	}
}

func TestFavorites_RepeatedAddKeepsTheFirstTime(t *testing.T) {
	t.Parallel()
	f := newMetaFixture(t)
	ctx := f.as(f.owner)
	first, err := addFavorite(ctx, f, FavoriteKindTable, f.orders)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	again, err := addFavorite(ctx, f, FavoriteKindTable, f.orders)
	if err != nil {
		t.Fatal(err)
	}
	a, b := first.(AddFavorite200JSONResponse), again.(AddFavorite200JSONResponse)
	listed := favoriteList(ctx, t, f)
	if !a.CreatedAt.Equal(b.CreatedAt) || len(listed) != 1 || !listed[0].CreatedAt.Equal(b.CreatedAt) {
		t.Fatalf("created_at: first %v, again %v, listed %v", a.CreatedAt, b.CreatedAt, listed)
	}
}
