package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// catalogTableJSON is the Iceberg REST load-table answer for one column with an
// id and no snapshot.
func catalogTableJSON(schemaID int, props map[string]string) map[string]any {
	return map[string]any{
		"metadata-location": "s3://m/t/metadata.json",
		"metadata": map[string]any{
			"format-version":      2,
			"table-uuid":          "a1b2c3d4-e5f6-0000-0000-000000000001",
			"location":            "s3://m/t",
			"current-schema-id":   schemaID,
			"current-snapshot-id": nil,
			"properties":          props,
			"schemas": []map[string]any{{
				"schema-id": schemaID,
				"fields": []map[string]any{{
					"id": 7, "name": "email", "type": "string", "required": false, "doc": "",
				}},
			}},
			"snapshots": []any{},
		},
	}
}

func writeTagHandler(t *testing.T, server *httptest.Server, userIdentity bool) (*API, *auditLog, openapi_types.UUID, context.Context) {
	t.Helper()
	gdb := testdb.New(t)
	ctx := context.Background()
	q := repo.New(gdb)
	password := "x"
	user := model.User{ID: model.UUID(repo.NewUUID()), Name: "admin@tags.test", Email: model.Text("admin@tags.test"), Role: model.Text("admin"), PasswordHash: &password}
	if err := gdb.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	adminCtx := ctxAs(string(user.ID), "admin")
	adminUUID := repo.PGUUID(string(user.ID))
	connCfg := `{"url":"` + server.URL + `","warehouse":"wh"}`
	if userIdentity {
		connCfg = `{"url":"` + server.URL + `","warehouse":"wh","user_identity":"true"}`
	}
	conn, err := q.CreateCatalogConnection(ctx, db.CreateCatalogConnectionParams{
		ID: repo.PGUUID(repo.NewUUID()), Name: "tags-source", Type: "iceberg",
		Url: server.URL, Config: []byte(connCfg), CreatedBy: adminUUID,
	})
	if err != nil {
		t.Fatal(err)
	}
	warehouse, connector := "wh", model.Text("iceberg")
	catalog := model.Catalog{
		ID: model.UUID(repo.NewUUID()), ConnectionID: model.UUID(repo.UUIDString(conn.ID)), Name: "wh",
		Warehouse: &warehouse, Connector: &connector, Origin: "source",
	}
	if err := gdb.Create(&catalog).Error; err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DataPolicies: config.DataPoliciesOPA}
	log := &auditLog{}
	h := testAPI(handlerFields{
		store: gdb, connections: testRegistry(t), audit: log,
		settings: SettingsFromConfig(cfg), tx: storeTx{db: gdb},
	})
	return h, log, openapi_types.UUID(uuid.MustParse(string(catalog.ID))), adminCtx
}

// TestUpdateTableColumnTags_RetriesConflict: a commit that meets a concurrent
// change of the table is refused once, re-read and re-applied, and the second
// attempt succeeds (ADR 0033's acceptance criterion).
func TestUpdateTableColumnTags_RetriesConflict(t *testing.T) {
	t.Parallel()
	var gets, commits atomic.Int32
	var lastCommit []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/config":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/sales/tables/orders":
			// The schema id advances between the read and the re-read, as a
			// concurrent commit would.
			schemaID := 0
			if gets.Add(1) > 1 {
				schemaID = 1
			}
			_ = json.NewEncoder(w).Encode(catalogTableJSON(schemaID, map[string]string{}))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/namespaces/sales/tables/orders":
			if commits.Add(1) == 1 {
				w.WriteHeader(http.StatusConflict)
				return
			}
			lastCommit, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h, _, catalogID, adminCtx := writeTagHandler(t, srv, false)
	tags := []string{"pii"}
	resp, err := h.UpdateTableColumnTags(adminCtx, UpdateTableColumnTagsRequestObject{
		Id: catalogID, Schema: "sales", Table: "orders",
		Body: &UpdateTableColumnTagsJSONRequestBody{Columns: []ColumnTagUpdate{{Name: "email", Tags: &tags}}},
	})
	if err != nil {
		t.Fatalf("UpdateTableColumnTags: %v", err)
	}
	if _, ok := resp.(UpdateTableColumnTags200JSONResponse); !ok {
		t.Fatalf("response = %T, want 200", resp)
	}
	if commits.Load() != 2 || gets.Load() != 2 {
		t.Fatalf("commits = %d gets = %d, want 2 and 2 (one refused, one re-read and re-applied)", commits.Load(), gets.Load())
	}
	// The second commit uses the schema id of the re-read, not the stale one.
	var body struct {
		Requirements []map[string]any `json:"requirements"`
	}
	if err := json.Unmarshal(lastCommit, &body); err != nil {
		t.Fatalf("decode last commit: %v\n%s", err, lastCommit)
	}
	if body.Requirements[0]["type"] != "assert-current-schema-id" || body.Requirements[0]["current-schema-id"] != float64(1) {
		t.Fatalf("last commit requirements = %v, want current-schema-id 1 from the re-read", body.Requirements)
	}
}

// TestUpdateTableColumnTags_BasedOnConflict: a write that names based_on is
// refused when the column's tags no longer match, so a concurrent change is not
// overwritten.
func TestUpdateTableColumnTags_BasedOnConflict(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/config":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/sales/tables/orders":
			// The live table already has pii,restricted: the caller's baseline of
			// [pii] is stale.
			_ = json.NewEncoder(w).Encode(catalogTableJSON(0, map[string]string{"tag.column.7": "pii,restricted"}))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h, _, catalogID, adminCtx := writeTagHandler(t, srv, false)
	tags, basedOn := []string{"pii", "contact"}, []string{"pii"}
	resp, err := h.UpdateTableColumnTags(adminCtx, UpdateTableColumnTagsRequestObject{
		Id: catalogID, Schema: "sales", Table: "orders",
		Body: &UpdateTableColumnTagsJSONRequestBody{Columns: []ColumnTagUpdate{{Name: "email", Tags: &tags, BasedOn: &basedOn}}},
	})
	if err != nil {
		t.Fatalf("UpdateTableColumnTags: %v", err)
	}
	conflict, ok := resp.(UpdateTableColumnTags409JSONResponse)
	if !ok || conflict.Code != ErrorCodeConcurrentChange {
		t.Fatalf("response = %T %+v, want 409 concurrent_change", resp, resp)
	}
}

// TestUpdateTableColumnTags_RefusesPerUserIdentity: a connection that
// authorizes each user with their own token cannot be written with the
// connection's credential, so the write is refused (ADR 0033).
func TestUpdateTableColumnTags_RefusesPerUserIdentity(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer srv.Close()

	h, _, catalogID, adminCtx := writeTagHandler(t, srv, true)
	tags := []string{"pii"}
	resp, err := h.UpdateTableColumnTags(adminCtx, UpdateTableColumnTagsRequestObject{
		Id: catalogID, Schema: "sales", Table: "orders",
		Body: &UpdateTableColumnTagsJSONRequestBody{Columns: []ColumnTagUpdate{{Name: "email", Tags: &tags}}},
	})
	if err != nil {
		t.Fatalf("UpdateTableColumnTags: %v", err)
	}
	conflict, ok := resp.(UpdateTableColumnTags409JSONResponse)
	if !ok || conflict.Code != ErrorCodeDataPoliciesUnsupported {
		t.Fatalf("response = %T %+v, want 409 data_policies_unsupported", resp, resp)
	}
}

// TestUpdateTableColumnTags_CatalogRefusalCode: a 401, 403 or 400 from the
// catalog carries catalog_refused, so the UI tells it apart from Baleia's own
// permission and validation refusals.
func TestUpdateTableColumnTags_CatalogRefusalCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		code   int
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, code: http.StatusForbidden},
		{name: "forbidden", status: http.StatusForbidden, code: http.StatusForbidden},
		{name: "bad request", status: http.StatusBadRequest, code: http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.URL.Path == "/v1/config":
					_ = json.NewEncoder(w).Encode(map[string]any{})
				case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/sales/tables/orders":
					w.WriteHeader(tc.status)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			h, _, catalogID, adminCtx := writeTagHandler(t, srv, false)
			tags := []string{"pii"}
			resp, err := h.UpdateTableColumnTags(adminCtx, UpdateTableColumnTagsRequestObject{
				Id: catalogID, Schema: "sales", Table: "orders",
				Body: &UpdateTableColumnTagsJSONRequestBody{Columns: []ColumnTagUpdate{{Name: "email", Tags: &tags}}},
			})
			if err != nil {
				t.Fatalf("UpdateTableColumnTags: %v", err)
			}
			switch tc.code {
			case http.StatusForbidden:
				got, ok := resp.(UpdateTableColumnTags403JSONResponse)
				if !ok || got.Code != ErrorCodeCatalogRefused {
					t.Fatalf("response = %T %+v, want 403 catalog_refused", resp, resp)
				}
			case http.StatusUnprocessableEntity:
				got, ok := resp.(UpdateTableColumnTags422JSONResponse)
				if !ok || got.Code != ErrorCodeCatalogRefused {
					t.Fatalf("response = %T %+v, want 422 catalog_refused", resp, resp)
				}
			}
		})
	}
}
