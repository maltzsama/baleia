package icebergrest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/connections"
)

// TestBearer_ReuseWindow: a client-credentials token is reused until 30 s
// before it expires, or for half its life when it lives less than that, so a
// caller never gets a token past its expiry.
func TestBearer_ReuseWindow(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		expiresIn int
		want      time.Duration
	}{
		{"an hour", 3600, 3600*time.Second - 30*time.Second},
		{"twenty seconds", 20, 10 * time.Second},
		{"no stated lifetime", 0, time.Minute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				_ = r.ParseForm()
				if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("client_id") != "id" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": tt.expiresIn})
			}))
			defer srv.Close()
			c := New(srv.URL, Auth{ClientID: "id", ClientSecret: "s"}, nil, srv.Client())
			start := time.Now()
			tok, expiry, err := c.Bearer(context.Background())
			if err != nil || tok != "tok" {
				t.Fatalf("Bearer = %q, %v", tok, err)
			}
			if got := expiry.Sub(start); got > tt.want+time.Second || got < tt.want-time.Second {
				t.Errorf("reused for %s, want %s", got, tt.want)
			}
			if _, _, err := c.Bearer(context.Background()); err != nil || calls != 1 {
				t.Errorf("second call fetched again (%d calls, %v)", calls, err)
			}
		})
	}
}

func TestBearer_StaticAndAnonymous(t *testing.T) {
	t.Parallel()
	tok, expiry, err := New("http://x", Auth{Token: "static"}, nil, http.DefaultClient).Bearer(context.Background())
	if err != nil || tok != "static" || !expiry.IsZero() {
		t.Errorf("static = %q, %v, %v", tok, expiry, err)
	}
	tok, _, err = New("http://x", Auth{}, nil, http.DefaultClient).Bearer(context.Background())
	if err != nil || tok != "" {
		t.Errorf("anonymous = %q, %v", tok, err)
	}
}

// TestLoadTable_BadRequestIsUnsupported: Unity answers a plain Delta table with
// 400. Only a reader built for it reports that as ErrTableUnsupported; every
// other reader keeps the plain status error, and other statuses stay errors.
func TestLoadTable_BadRequestIsUnsupported(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/config":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/v1/namespaces/s/tables/delta":
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	list := func(context.Context) ([]connections.CatalogRef, error) { return nil, nil }
	same := func(c string) string { return c }
	ref := func(name string) connections.TableRef {
		return connections.TableRef{Catalog: "c", Namespace: connections.Namespace{"s"}, Name: name}
	}
	ctx := context.Background()

	tolerant := New(srv.URL, Auth{}, nil, srv.Client()).ReaderSkippingUnsupported(list, same, nil)
	if _, err := tolerant.LoadTable(ctx, ref("delta")); !errors.Is(err, connections.ErrTableUnsupported) {
		t.Errorf("400 on a tolerant reader = %v, want ErrTableUnsupported", err)
	}
	if _, err := tolerant.LoadTable(ctx, ref("broken")); err == nil || errors.Is(err, connections.ErrTableUnsupported) {
		t.Errorf("500 on a tolerant reader = %v, want a plain error", err)
	}
	strict := New(srv.URL, Auth{}, nil, srv.Client()).ReaderWithCatalogs(list, same)
	if _, err := strict.LoadTable(ctx, ref("delta")); err == nil || errors.Is(err, connections.ErrTableUnsupported) {
		t.Errorf("400 on a strict reader = %v, want a plain error", err)
	}
}

// TestListTables_Classifier: tables the classifier names come back marked
// unsupported; a failing classifier leaves the listing unmarked.
func TestListTables_Classifier(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/config":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/v1/namespaces/s/tables":
			_ = json.NewEncoder(w).Encode(map[string]any{"identifiers": []map[string]any{
				{"namespace": []string{"s"}, "name": "ok"},
				{"namespace": []string{"s"}, "name": "bad"},
			}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	list := func(context.Context) ([]connections.CatalogRef, error) { return nil, nil }
	same := func(c string) string { return c }
	ns := connections.Namespace{"s"}
	reason := connections.Unsupported{Code: connections.UnsupportedKind, Detail: "K"}

	marks := func(context.Context, string, connections.Namespace) (map[string]connections.Unsupported, error) {
		return map[string]connections.Unsupported{"bad": reason}, nil
	}
	r := New(srv.URL, Auth{}, nil, srv.Client()).ReaderSkippingUnsupported(list, same, marks)
	tables, _, err := r.ListTables(context.Background(), "c", ns, "")
	if err != nil || len(tables) != 2 || tables[0].Unsupported.Is() || tables[1].Unsupported != reason {
		t.Fatalf("ListTables = %+v, %v; want ok readable and bad marked", tables, err)
	}

	broken := func(context.Context, string, connections.Namespace) (map[string]connections.Unsupported, error) {
		return nil, errors.New("boom")
	}
	r = New(srv.URL, Auth{}, nil, srv.Client()).ReaderSkippingUnsupported(list, same, broken)
	tables, _, err = r.ListTables(context.Background(), "c", ns, "")
	if err != nil || len(tables) != 2 || tables[0].Unsupported.Is() || tables[1].Unsupported.Is() {
		t.Fatalf("ListTables with a failing classifier = %+v, %v; want both unmarked", tables, err)
	}
}

// TestViews: Trino's Iceberg REST views list across pages and load with their
// Trino SQL, default namespace and run-as owner (DEFINER); an INVOKER view has
// no owner, and a server without the view endpoints has no views.
func TestViews(t *testing.T) {
	t.Parallel()
	view := func(owner string) map[string]any {
		props := map[string]any{}
		if owner != "" {
			props["trino.run-as-owner"] = owner
		}
		return map[string]any{"metadata": map[string]any{
			"current-version-id": 2,
			"properties":         props,
			"versions": []map[string]any{
				{"version-id": 1, "representations": []map[string]any{{"type": "sql", "sql": "SELECT 1", "dialect": "trino"}}},
				{"version-id": 2, "default-catalog": "lake", "default-namespace": []string{"sales"},
					"representations": []map[string]any{
						{"type": "sql", "sql": "SELECT * FROM spark_only", "dialect": "spark"},
						{"type": "sql", "sql": "SELECT * FROM orders", "dialect": "trino"},
					}},
			},
		}}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/config":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/v1/namespaces/sales/views":
			if r.URL.Query().Get("pageToken") == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"identifiers": []map[string]any{{"name": "v_definer"}}, "next-page-token": "p2"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"identifiers": []map[string]any{{"name": "v_invoker"}}})
		case "/v1/namespaces/sales/views/v_definer":
			_ = json.NewEncoder(w).Encode(view("baleia_admin"))
		case "/v1/namespaces/sales/views/v_invoker":
			_ = json.NewEncoder(w).Encode(view(""))
		case "/v1/namespaces/sales/views/v_spark":
			_, _ = w.Write([]byte(`{"metadata-location":"s3://v/2.json","metadata":{"current-version-id":2,"properties":{"comment":"by day"},
				"schemas":[{"schema-id":0,"fields":[{"name":"old","type":"long"}]},
				{"schema-id":1,"fields":[{"name":"day","type":"date","required":true,"doc":"d"},{"name":"tags","type":{"type":"list","element":"string"}}]}],
				"versions":[{"version-id":1,"schema-id":0},{"version-id":2,"schema-id":1,"representations":[{"type":"sql","sql":"SELECT 1","dialect":"spark"}]}]}}`))
		case "/v1/namespaces/sales/views/v_noschema":
			_, _ = w.Write([]byte(`{"metadata":{"current-version-id":1,"versions":[{"version-id":1,"schema-id":7}]}}`))
		case "/v1/namespaces/sales/views/v_emptied":
			_, _ = w.Write([]byte(`{"metadata":{"current-version-id":1,"versions":[{"version-id":1,"representations":[
				{"type":"sql","sql":"SELECT 1","dialect":"spark"},{"type":"sql","sql":"","dialect":"trino"}]}]}}`))
		case "/v1/namespaces/sales/views/v_unnamed":
			_, _ = w.Write([]byte(`{"metadata":{"current-version-id":1,"versions":[{"version-id":1,"representations":[{"type":"sql","sql":"SELECT 1"}]}]}}`))
		case "/v1/namespaces/sales/views/v_partly_unnamed":
			_, _ = w.Write([]byte(`{"metadata":{"current-version-id":1,"versions":[{"version-id":1,"representations":[
				{"type":"sql","sql":"SELECT 1","dialect":"spark"},{"type":"sql","sql":"SELECT 1"}]}]}}`))
		case "/v1/namespaces/sales/views/v_garbled":
			_, _ = w.Write([]byte(`{"metadata": x`))
		case "/v1/namespaces/sales/views/v_broken":
			w.WriteHeader(http.StatusInternalServerError)
		case "/v1/namespaces/sales/views/v_busy":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/v1/namespaces/closed/views":
			w.WriteHeader(http.StatusForbidden)
		case "/v1/namespaces/legacy/views":
			w.WriteHeader(http.StatusNotImplemented)
		case "/v1/namespaces/flaky/views":
			if r.URL.Query().Get("pageToken") == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"identifiers": []map[string]any{{"name": "v1"}}, "next-page-token": "p2"})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	list := func(context.Context) ([]connections.CatalogRef, error) { return nil, nil }
	same := func(c string) string { return c }
	r := New(srv.URL, Auth{}, nil, srv.Client()).ReaderWithCatalogs(list, same)
	vr, ok := r.(connections.ViewReader)
	if !ok {
		t.Fatal("the Iceberg REST reader does not read views")
	}
	ctx := context.Background()
	names, err := vr.ListViews(ctx, "c", connections.Namespace{"sales"})
	if err != nil || len(names) != 2 || names[0] != "v_definer" || names[1] != "v_invoker" {
		t.Fatalf("ListViews = %v, %v", names, err)
	}
	definer, err := vr.LoadView(ctx, "c", connections.Namespace{"sales"}, "v_definer")
	if err != nil || definer.Owner != "baleia_admin" || definer.SQL != "SELECT * FROM orders" ||
		definer.DefaultCatalog != "lake" || len(definer.DefaultSchema) != 1 || definer.DefaultSchema[0] != "sales" {
		t.Fatalf("LoadView DEFINER = %+v, %v", definer, err)
	}
	invoker, err := vr.LoadView(ctx, "c", connections.Namespace{"sales"}, "v_invoker")
	if err != nil || invoker.Owner != "" {
		t.Fatalf("LoadView INVOKER = %+v, %v", invoker, err)
	}
	// v_noschema has no SQL at all: that says nothing about which engines run it.
	for name, other := range map[string]bool{"v_spark": true, "v_noschema": false, "v_emptied": false, "v_unnamed": false, "v_partly_unnamed": false} {
		if v, err := vr.LoadView(ctx, "c", connections.Namespace{"sales"}, name); err == nil || errors.Is(err, connections.ErrViewOtherDialect) != other {
			t.Errorf("LoadView(%s) = %+v, %v; want other dialect: %v", name, v, err, other)
		}
	}
	if names, err := vr.ListViews(ctx, "c", connections.Namespace{"legacy"}); err != nil || len(names) != 0 {
		t.Fatalf("ListViews without view endpoints = %v, %v", names, err)
	}
	if names, err := vr.ListViews(ctx, "c", connections.Namespace{"gone"}); err != nil || len(names) != 0 {
		t.Fatalf("ListViews of a missing namespace = %v, %v", names, err)
	}
	ref := func(name string) connections.TableRef {
		return connections.TableRef{Catalog: "c", Namespace: connections.Namespace{"sales"}, Name: name, Type: "VIEW"}
	}
	meta, err := vr.LoadViewMeta(ctx, ref("v_spark"))
	want := []connections.Column{
		{Name: "day", NativeType: "date", Comment: "d", Position: 1},
		{Name: "tags", NativeType: "list<string>", Nullable: true, Position: 2},
	}
	if err != nil || !slices.Equal(meta.Columns, want) || meta.Comment != "by day" ||
		meta.Ref.Type != "VIEW" || meta.Properties["metadata_location"] != "s3://v/2.json" {
		t.Fatalf("LoadViewMeta = %+v, %v", meta, err)
	}
	for name, unsupported := range map[string]bool{"v_noschema": true, "v_garbled": true, "v_broken": false, "v_busy": false} {
		_, err := vr.LoadViewMeta(ctx, ref(name))
		if err == nil || errors.Is(err, connections.ErrTableUnsupported) != unsupported || errors.Is(err, connections.ErrViewFailed) != (name == "v_broken") {
			t.Errorf("LoadViewMeta(%s) = %v, unsupported want %v", name, err, unsupported)
		}
	}
	if _, err := vr.LoadViewMeta(ctx, ref("v_gone")); !errors.Is(err, connections.ErrNotFound) || errors.Is(err, connections.ErrTableUnsupported) {
		t.Errorf("LoadViewMeta of a dropped view = %v, want not found", err)
	}
	if _, err := vr.ListViews(ctx, "c", connections.Namespace{"closed"}); !errors.Is(err, connections.ErrViewsUnlisted) {
		t.Errorf("ListViews refused = %v, want views unlisted", err)
	}
	// A later page that fails is an error: the views on it would go unchecked.
	if names, err := vr.ListViews(ctx, "c", connections.Namespace{"flaky"}); err == nil {
		t.Fatalf("ListViews with a failing later page = %v, want an error", names)
	}
}

func TestLoadViewMeta_TokenFailure(t *testing.T) {
	t.Parallel()
	for name, refuse := range map[string]func(http.ResponseWriter){
		"refused": func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) },
		"garbled": func(w http.ResponseWriter) { _, _ = w.Write([]byte("{x")) },
	} {
		var expired atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/token" && expired.Load():
				refuse(w)
			case r.URL.Path == "/token":
				_, _ = w.Write([]byte(`{"access_token":"t","expires_in":3600}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		defer srv.Close()
		c := New(srv.URL, Auth{ClientID: "id", ClientSecret: "s", TokenURI: srv.URL + "/token"}, nil, srv.Client())
		vr, ok := c.Reader(nil, func(string) string { return "" }).(connections.ViewReader)
		if !ok {
			t.Fatal("the Iceberg REST reader does not read views")
		}
		if _, err := vr.ListViews(t.Context(), "c", connections.Namespace{"s"}); err != nil {
			t.Fatal(err)
		}
		expired.Store(true)
		c.expiry = time.Time{}
		_, err := vr.LoadViewMeta(t.Context(), connections.TableRef{Catalog: "c", Namespace: connections.Namespace{"s"}, Name: "v"})
		if err == nil || errors.Is(err, connections.ErrTableUnsupported) {
			t.Errorf("%s token: LoadViewMeta = %v, want the failure to sign in", name, err)
		}
	}
}

// TestColumnsOfKeepsIDsAndToTableMetaRequirements: columnsOf carries each
// column's id, and toTableMeta carries the current schema and snapshot ids,
// so a tag write can build its optimistic-concurrency requirements (ADR 0033).
func TestColumnsOfKeepsIDsAndToTableMetaRequirements(t *testing.T) {
	t.Parallel()
	snapshot := int64(42)
	cols, ok := columnsOf([]schema{{SchemaID: 3, Fields: []struct {
		ID       int             `json:"id"`
		Name     string          `json:"name"`
		Type     json.RawMessage `json:"type"`
		Required bool            `json:"required"`
		Doc      string          `json:"doc"`
	}{{ID: 7, Name: "email", Type: json.RawMessage(`"string"`), Required: true, Doc: "address"}}}}, 3)
	if !ok || len(cols) != 1 || cols[0].ID != 7 {
		t.Fatalf("columnsOf = %+v, want the id 7 kept", cols)
	}
	meta := toTableMeta(connections.TableRef{Name: "orders"}, "loc", tableMetadata{
		CurrentSchemaID: 3, CurrentSnapshot: &snapshot, Properties: map[string]string{"tag.column.7": "pii"},
	})
	if meta.CurrentSchemaID != 3 || meta.CurrentSnapshotID == nil || *meta.CurrentSnapshotID != 42 {
		t.Fatalf("requirements = %d, %v, want schema 3 and snapshot 42", meta.CurrentSchemaID, meta.CurrentSnapshotID)
	}
	if meta.TableProperties["tag.column.7"] != "pii" {
		t.Fatalf("table properties = %v, want tag.column.7", meta.TableProperties)
	}

	// A catalog may report "no snapshot" as -1 rather than absent: normalize it.
	minusOne := int64(-1)
	empty := toTableMeta(connections.TableRef{Name: "orders"}, "loc", tableMetadata{CurrentSnapshot: &minusOne})
	if empty.CurrentSnapshotID != nil {
		t.Fatalf("current snapshot = %v, want nil for -1", empty.CurrentSnapshotID)
	}
}

// TestUpdateTableRequirements: a commit asserts the current schema id (even 0)
// and the table uuid, the fields the Iceberg REST catalog expects (ADR 0033).
func TestUpdateTableRequirements(t *testing.T) {
	t.Parallel()
	req := updateTableRequest{
		Identifier: tableIdentifier{Namespace: []string{"sales"}, Name: "orders"},
		Requirements: []any{
			currentSchemaRequirement{Type: "assert-current-schema-id", CurrentSchemaID: 0},
			tableUUIDRequirement{Type: "assert-table-uuid", UUID: "6a5a-4e"},
		},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Requirements []map[string]any `json:"requirements"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Requirements) != 2 {
		t.Fatalf("requirements = %v, want two", body.Requirements)
	}
	if body.Requirements[0]["type"] != "assert-current-schema-id" || body.Requirements[0]["current-schema-id"] != float64(0) {
		t.Fatalf("schema requirement = %v, want current-schema-id 0 present", body.Requirements[0])
	}
	if body.Requirements[1]["type"] != "assert-table-uuid" || body.Requirements[1]["uuid"] != "6a5a-4e" {
		t.Fatalf("uuid requirement = %v, want uuid 6a5a-4e", body.Requirements[1])
	}
}

// TestUpdateTableCommit: the commit posts the exact JSON the Iceberg REST
// catalog expects — the current schema id (even 0), the table uuid, and the
// property updates — so a write is accepted (ADR 0033).
func TestUpdateTableCommit(t *testing.T) {
	t.Parallel()
	var got []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/config":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/v1/namespaces/s/tables/orders":
			var err error
			got, err = io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read body: %v", err)
			}
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	updater := New(srv.URL, Auth{}, nil, srv.Client()).Updater(func(c string) string { return c })
	err := updater.UpdateTable(context.Background(), connections.TableUpdate{
		Ref:              connections.TableRef{Catalog: "c", Namespace: connections.Namespace{"s"}, Name: "orders"},
		SetProperties:    map[string]string{"tag.column.7": "pii"},
		RemoveProperties: []string{"tag.column.8"},
		CurrentSchemaID:  0,
		TableUUID:        "a1b2c3d4",
	})
	if err != nil {
		t.Fatalf("UpdateTable: %v", err)
	}

	var body struct {
		Requirements []map[string]any `json:"requirements"`
		Updates      []struct {
			Action   string            `json:"action"`
			Updates  map[string]string `json:"updates"`
			Removals []string          `json:"removals"`
		} `json:"updates"`
	}
	if err := json.Unmarshal(got, &body); err != nil {
		t.Fatalf("decode commit: %v\n%s", err, got)
	}
	if len(body.Requirements) != 2 ||
		body.Requirements[0]["type"] != "assert-current-schema-id" || body.Requirements[0]["current-schema-id"] != float64(0) ||
		body.Requirements[1]["type"] != "assert-table-uuid" || body.Requirements[1]["uuid"] != "a1b2c3d4" {
		t.Fatalf("requirements = %v", body.Requirements)
	}
	if len(body.Updates) != 2 {
		t.Fatalf("updates = %v, want set-properties and remove-properties", body.Updates)
	}
	if body.Updates[0].Action != "set-properties" || body.Updates[0].Updates["tag.column.7"] != "pii" {
		t.Fatalf("set-properties = %v", body.Updates[0])
	}
	if body.Updates[1].Action != "remove-properties" || !slices.Equal(body.Updates[1].Removals, []string{"tag.column.8"}) {
		t.Fatalf("remove-properties = %v", body.Updates[1])
	}
}
