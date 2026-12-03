package api

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/lookup"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

type fakeLookupStore struct {
	rows []lookup.Row
	got  lookup.Query
}

func (f *fakeLookupStore) LookupRows(_ context.Context, q lookup.Query) ([]lookup.Row, error) {
	f.got = q
	return f.rows, nil
}

func lookupHandlers(store lookup.Store) *OpsHandlers {
	return &OpsHandlers{core: &core{}, lookup: lookup.New(store)}
}

// TestLookupResources: only an administrator looks resources up; a search and a
// resolve both answer with the id, the name and the detail that tells names apart.
func TestLookupResources(t *testing.T) {
	t.Parallel()

	id := uuid.New()
	rows := []lookup.Row{{ID: id.String(), Name: "Ada", Detail: "ada@example.test"}, {ID: uuid.NewString(), Name: "Bob"}}
	// Every subtest has a store of its own, so they can run side by side.
	newHandler := func() (*OpsHandlers, *fakeLookupStore) {
		store := &fakeLookupStore{rows: rows}
		return lookupHandlers(store), store
	}
	admin := workloadRuleCtx(authzRoleAdmin)
	limit := 1

	t.Run("a member is refused and nothing is read", func(t *testing.T) {
		t.Parallel()
		h, store := newHandler()
		resp, err := h.LookupResources(workloadRuleCtx("member"), LookupResourcesRequestObject{Params: LookupResourcesParams{Kind: LookupKindUser}})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := resp.(LookupResources403JSONResponse); !ok {
			t.Fatalf("a member got %T, want 403", resp)
		}
		if store.got.Kind != "" {
			t.Errorf("the store was asked %+v for a member", store.got)
		}
	})

	t.Run("a search answers a page with a cursor", func(t *testing.T) {
		t.Parallel()
		h, _ := newHandler()
		resp, err := h.LookupResources(admin, LookupResourcesRequestObject{Params: LookupResourcesParams{Kind: LookupKindUser, Limit: &limit}})
		if err != nil {
			t.Fatal(err)
		}
		page, ok := resp.(LookupResources200JSONResponse)
		if !ok {
			t.Fatalf("got %T, want 200", resp)
		}
		if len(page.Data) != 1 || page.Data[0].Name != "Ada" || page.Data[0].Id != id {
			t.Fatalf("data = %+v", page.Data)
		}
		if page.Data[0].Detail == nil || *page.Data[0].Detail != "ada@example.test" {
			t.Errorf("detail = %v, want the e-mail", page.Data[0].Detail)
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			t.Errorf("next cursor = %v, want one: the store had a second row", page.NextCursor)
		}
	})

	t.Run("ids resolve without a search or a cursor", func(t *testing.T) {
		t.Parallel()
		h, store := newHandler()
		ids := []openapi_types.UUID{id}
		resp, err := h.LookupResources(admin, LookupResourcesRequestObject{Params: LookupResourcesParams{Kind: LookupKindUser, Ids: &ids}})
		if err != nil {
			t.Fatal(err)
		}
		page := resp.(LookupResources200JSONResponse)
		if page.NextCursor != nil {
			t.Errorf("next cursor = %v, want none for ids", *page.NextCursor)
		}
		if len(store.got.IDs) != 1 || store.got.IDs[0] != id.String() {
			t.Errorf("store asked %+v, want the id", store.got)
		}
		if page.Data[1].Detail != nil {
			t.Errorf("a row with no detail came with %q", *page.Data[1].Detail)
		}
	})

	t.Run("a bad parameter is a validation error", func(t *testing.T) {
		t.Parallel()
		h, _ := newHandler()
		tooMany := 51
		for name, params := range map[string]LookupResourcesParams{
			"kind":  {Kind: "catalog"},
			"limit": {Kind: LookupKindTeam, Limit: &tooMany},
		} {
			resp, err := h.LookupResources(admin, LookupResourcesRequestObject{Params: params})
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if _, ok := resp.(LookupResources422JSONResponse); !ok {
				t.Errorf("%s: got %T, want 422", name, resp)
			}
		}
	})
}
