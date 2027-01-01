package activities

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/opaclient"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestTagDataLowercases: the data.tags the hosted Rego check reads is keyed by
// the schema and table lowercase, as Trino resolves them.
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

// TestCheckRegoAccessLowercasesNames: the check asks the hosted Rego with the
// lowercase names Trino sends, so a column stored as "Email" and tagged pii is
// masked (ADR 0033). With the stored names it would find nothing and refuse a
// correct policy.
func TestCheckRegoAccessLowercasesNames(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	q := repo.New(gdb)

	userID := uuid.NewString()
	pw := "x"
	if err := gdb.Create(&model.User{
		ID: model.UUID(userID), Name: "ana@test", Email: model.Text("ana@test"),
		Role: model.Text("member"), PasswordHash: &pw,
	}).Error; err != nil {
		t.Fatal(err)
	}
	conn := model.CatalogConnection{ID: model.UUID(repo.NewUUID()), Name: "source", Type: "iceberg", URL: "http://x"}
	engConn := model.CatalogConnection{ID: model.UUID(repo.NewUUID()), Name: "eng", Type: "trino", URL: "http://x"}
	if err := gdb.Create(&conn).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&engConn).Error; err != nil {
		t.Fatal(err)
	}
	wh, connector := "wh", model.Text("iceberg")
	catalog := model.Catalog{
		ID: model.UUID(repo.NewUUID()), ConnectionID: conn.ID, Name: "wh",
		Warehouse: &wh, Connector: &connector, Origin: "source",
	}
	if err := gdb.Create(&catalog).Error; err != nil {
		t.Fatal(err)
	}
	engine := model.Engine{
		ID: model.UUID(repo.NewUUID()), Name: "e", Kind: "trino", Class: "federated",
		ConnectionID: engConn.ID, IdentityMode: model.Text("connection"), DataPolicies: true, Enabled: true,
	}
	if err := gdb.Create(&engine).Error; err != nil {
		t.Fatal(err)
	}
	binding := model.CatalogBinding{
		ID: model.UUID(repo.NewUUID()), CatalogID: catalog.ID, EngineID: engine.ID,
		EngineCatalogName: "lake", Mode: "managed", Enabled: true, LifecycleState: "active",
	}
	if err := gdb.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	row, err := q.UpsertMetadataTable(ctx, db.UpsertMetadataTableParams{
		CatalogID: repo.PGUUID(string(catalog.ID)), Namespace: []string{"Sales"}, Name: "Orders", Kind: "table",
		Fingerprint: "fp", Properties: []byte(`{"tag.column.7":"pii"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{7}
	if err := q.InsertMetadataColumns(ctx, db.InsertMetadataColumnsParams{
		TableID: row.ID, TypeSystem: "iceberg", Ordinals: []int32{1}, Names: []string{"Email"},
		NativeTypes: []string{"string"}, Nullables: []bool{true}, Comments: []string{""}, IDs: ids,
	}); err != nil {
		t.Fatal(err)
	}

	// The validator masks the lowercase column name Trino sends, and nothing
	// else: a check that asked with the stored name "Email" would get no mask.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input json.RawMessage `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var input struct {
			Action struct {
				Operation string `json:"operation"`
				Resource  struct {
					Column *struct {
						ColumnName string `json:"columnName"`
					} `json:"column"`
				} `json:"resource"`
			} `json:"action"`
		}
		_ = json.Unmarshal(req.Input, &input)
		if input.Action.Operation == "GetColumnMask" && input.Action.Resource.Column != nil &&
			input.Action.Resource.Column.ColumnName == "email" {
			_ = json.NewEncoder(w).Encode(map[string]any{"columnMask": map[string]any{"expression": "NULL"}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer srv.Close()

	a := &Activities{
		store:        q,
		regoStore:    repo.NewDataPolicies(gdb),
		opaValidator: opaclient.NewClient(srv.URL),
		cfg:          &config.Config{},
	}
	draft := datapolicy.RegoDraft{
		CatalogID: uuid.MustParse(string(catalog.ID)), TestUser: "u_" + userID,
		ProtectedSchema: "Sales", ProtectedTable: "Orders",
	}
	errs, err := a.checkRegoAccess(ctx, draft)
	if err != nil {
		t.Fatalf("checkRegoAccess: %v", err)
	}
	if len(errs) != 0 {
		t.Fatalf("checkRegoAccess returned errors for a column tagged pii: %v", errs)
	}
}
