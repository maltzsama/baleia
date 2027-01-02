package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/datapolicy/viewsql"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/fake"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"
)

// typedEngine is a fake engine that types every expression it is asked
// about: a filter is boolean, a mask keeps its column's varchar.
type typedEngine struct{ *fake.Engine }

func (typedEngine) ExpressionTypes(_ context.Context, _ []string, exprs []string) ([]string, error) {
	if len(exprs) == 1 {
		return []string{"boolean"}, nil
	}
	return []string{"varchar", "varchar"}, nil
}

// typedEngines serves a typedEngine for every engine but the down ones.
type typedEngines struct{ down map[db.UUID]bool }

// wrappedEngine stands for the manager's wrapper: it embeds the Engine
// interface only, so the adapter's extensions are reachable through Unwrap.
type wrappedEngine struct{ queryengine.Engine }

func (w wrappedEngine) Unwrap() queryengine.Engine { return w.Engine }

func (e typedEngines) Get(_ context.Context, id db.UUID) (queryengine.Engine, error) {
	if e.down[id] {
		return nil, errors.New("engine unavailable")
	}
	return wrappedEngine{typedEngine{fake.New(fake.Options{})}}, nil
}

func (typedEngines) DefaultTrino(context.Context) (queryengine.Engine, error) {
	return typedEngine{fake.New(fake.Options{})}, nil
}

// bundleObjects keeps bundles in memory.
type bundleObjects struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (o *bundleObjects) Put(_ context.Context, key string, data []byte, _ string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.objects == nil {
		o.objects = map[string][]byte{}
	}
	o.objects[key] = data
	return nil
}

func (o *bundleObjects) GetReader(_ context.Context, key string) (io.ReadCloser, string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	data, ok := o.objects[key]
	if !ok {
		return nil, "", errors.New("no such object")
	}
	return io.NopCloser(bytes.NewReader(data)), "application/gzip", nil
}

type dataPolicyFixture struct {
	gdb      *gorm.DB
	h        *API
	audit    *auditLog
	catalog  openapi_types.UUID
	engineID db.UUID
	admin    context.Context
	member   context.Context
	objects  *bundleObjects
	views    datapolicy.ViewInspection
}

// newDataPolicyFixture is one Polaris catalog bound as "lake" on a Trino
// engine that enforces data policies, owned by an admin, with data policies
// on for the deployment.
func newDataPolicyFixture(t *testing.T) *dataPolicyFixture {
	t.Helper()
	gdb := testdb.New(t)
	ctx := context.Background()
	q := repo.New(gdb)
	f := &dataPolicyFixture{gdb: gdb, audit: &auditLog{}, objects: &bundleObjects{}}
	user := func(email, role string) string {
		password := "x"
		row := model.User{ID: model.UUID(repo.NewUUID()), Name: email, Email: model.Text(email), Role: model.Text(role), PasswordHash: &password}
		if err := gdb.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return string(row.ID)
	}
	adminID := user("admin@policies.test", "admin")
	f.admin = ctxAs(adminID, "admin")
	f.member = ctxAs(user("member@policies.test", "member"), "member")
	adminUUID := repo.PGUUID(adminID)
	conn, err := q.CreateCatalogConnection(ctx, db.CreateCatalogConnectionParams{
		ID: repo.PGUUID(repo.NewUUID()), Name: "policies-source", Type: "polaris",
		Url: "http://polaris.test", Config: []byte(`{"url":"http://polaris.test"}`), CreatedBy: adminUUID,
	})
	if err != nil {
		t.Fatal(err)
	}
	engConn, err := q.CreateCatalogConnection(ctx, db.CreateCatalogConnectionParams{
		ID: repo.PGUUID(repo.NewUUID()), Name: "policies-engine", Type: "trino",
		Url: "http://trino.test", CreatedBy: adminUUID,
	})
	if err != nil {
		t.Fatal(err)
	}
	var cluster model.TrinoCluster
	if err := gdb.Order("name").First(&cluster).Error; err != nil {
		t.Fatal(err)
	}
	trinoCatalog, warehouse, connector, clusterID := model.Text("lake"), "wh", model.Text("iceberg"), cluster.ID
	catalog := model.Catalog{
		ID: model.UUID(repo.NewUUID()), ConnectionID: model.UUID(repo.UUIDString(conn.ID)), Name: "lake",
		TrinoCatalogName: &trinoCatalog, ClusterID: &clusterID, Warehouse: &warehouse, Connector: &connector, Origin: "source",
	}
	if err := gdb.Create(&catalog).Error; err != nil {
		t.Fatal(err)
	}
	f.catalog = openapi_types.UUID(uuid.MustParse(string(catalog.ID)))
	engine, err := q.CreateEngine(ctx, db.CreateEngineParams{
		Name: "policies_engine", Kind: "trino", Class: "federated", ConnectionID: engConn.ID,
		IdentityMode: "connection", CreatedBy: adminUUID,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.engineID = engine.ID
	on := true
	if _, err := q.UpdateEngine(ctx, db.UpdateEngineParams{ID: engine.ID, DataPolicies: &on}); err != nil {
		t.Fatal(err)
	}
	isoConnector := "iceberg"
	binding := model.CatalogBinding{
		ID: model.UUID(repo.NewUUID()), CatalogID: catalog.ID, EngineID: model.UUID(engine.ID.String()),
		EngineCatalogName: "lake", Connector: &isoConnector, Mode: "managed", Enabled: true, LifecycleState: "active",
	}
	if err := gdb.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		DataPolicies: config.DataPoliciesOPA, DataPolicyLease: time.Hour,
		TrinoAdminUser: "baleia_admin", TrinoServiceUser: "baleia", TrinoUserIdentity: "uuid",
	}
	f.h = testAPI(handlerFields{
		store: gdb, connections: testRegistry(t), engines: typedEngines{}, audit: f.audit,
		settings: SettingsFromConfig(cfg), tx: storeTx{db: gdb},
	})
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f.h.publisher = &datapolicy.Publisher{
		Store: f.h.policies, Objects: f.objects, Key: key, Lease: time.Hour, IdentityMode: "uuid",
		Trusted: map[string]bool{"baleia_admin": true, "baleia": true},
	}
	f.h.views = func(context.Context) (datapolicy.ViewInspection, error) { return f.views, nil }
	return f
}

func rowFilterBody(name, expr string) CreateDataPolicyRequest {
	mode := DataPolicyModePermissive
	return CreateDataPolicyRequest{
		Name: name, Kind: DataPolicyKindRowFilter, Schema: ptr("Sales"), Table: ptr("Orders"), Mode: &mode,
		Subjects: []DataPolicySubject{{Team: ptr(openapi_types.UUID(uuid.New()))}}, Expression: ptr(expr),
	}
}

func (f *dataPolicyFixture) create(t *testing.T, ctx context.Context, body CreateDataPolicyRequest) (int, string, DataPolicy) { //nolint:revive // thelper wants t first
	t.Helper()
	resp, err := f.h.CreateDataPolicy(ctx, CreateDataPolicyRequestObject{Id: f.catalog, Body: &body})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitCreateDataPolicyResponse(rec); err != nil {
		t.Fatal(err)
	}
	created, _ := resp.(CreateDataPolicy201JSONResponse)
	return rec.Code, rec.Body.String(), DataPolicy(created)
}

func TestDataPolicies_Authoring(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin

	code, body, row := f.create(t, ctx, rowFilterBody("eu", "region = 'EU'"))
	if code != 201 || row.Validation != DataPolicyValidationValid || row.Compiled == nil || *row.Compiled != "region = 'EU'" {
		t.Fatalf("create = %d %s", code, body)
	}
	if row.Schema != "sales" || row.Table != "orders" || row.Version != 1 {
		t.Fatalf("created = %+v, want a lowercase target at version 1", row)
	}
	// Trino 484's write rules under a row filter, for the policy screen.
	if want := (DataPolicyWrites{
		Insert: DataPolicyWriteEffectChecked, Update: DataPolicyWriteEffectRefused,
		Delete: DataPolicyWriteEffectVisibleRows, Merge: DataPolicyWriteEffectRefused,
	}); row.Writes != want {
		t.Fatalf("row filter writes = %+v, want %+v", row.Writes, want)
	}
	maskTemplate := DataPolicyTemplateNull
	mask := CreateDataPolicyRequest{
		Name: "hide-email", Kind: DataPolicyKindColumnMask, Schema: ptr("sales"), Table: ptr("orders"), Column: ptr("email"),
		Priority: ptr(int32(1)), Template: &maskTemplate,
		Subjects:   []DataPolicySubject{{Everyone: ptr(true), Except: &[]DataPolicySubject{{Group: ptr("auditors")}}}},
		Expression: ptr("CAST(NULL AS varchar)"),
	}
	code, body, created := f.create(t, ctx, mask)
	if code != 201 || created.Validation != DataPolicyValidationValid ||
		created.Template == nil || *created.Template != DataPolicyTemplateNull {
		t.Fatalf("create mask = %d %s", code, body)
	}
	if want := (DataPolicyWrites{
		Insert: DataPolicyWriteEffectRefused, Update: DataPolicyWriteEffectRefused,
		Delete: DataPolicyWriteEffectRefused, Merge: DataPolicyWriteEffectRefused,
	}); created.Writes != want {
		t.Fatalf("column mask writes = %+v, want every write refused", created.Writes)
	}

	// An expression outside the language is kept as an invalid draft.
	code, body, bad := f.create(t, ctx, rowFilterBody("mine", "owner = current_user"))
	if code != 201 || bad.Validation != DataPolicyValidationInvalid || bad.InvalidReason == nil || *bad.InvalidReason != "function_not_allowed" {
		t.Fatalf("invalid draft = %d %s", code, body)
	}

	if code, body, _ := f.create(t, ctx, rowFilterBody("eu", "region = 'UK'")); code != 409 || !strings.Contains(body, "name_in_use") {
		t.Fatalf("duplicate name = %d %s", code, body)
	}
	invalid := rowFilterBody("Bad Name", "region = 'EU'")
	invalid.Mode = nil
	if code, body, _ := f.create(t, ctx, invalid); code != 422 || !strings.Contains(body, `"field":"name"`) || !strings.Contains(body, `"field":"mode"`) {
		t.Fatalf("invalid fields = %d %s", code, body)
	}

	listResp, err := f.h.ListCatalogDataPolicies(ctx, ListCatalogDataPoliciesRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	list, ok := listResp.(ListCatalogDataPolicies200JSONResponse)
	if !ok || len(list.Policies) != 3 || !list.Enabled || !list.Draft || len(list.Names) != 1 || list.Names[0] != "lake" {
		t.Fatalf("list = %+v", listResp)
	}

	update := UpdateDataPolicyRequest{
		Name: "eu", Kind: DataPolicyKindRowFilter, Schema: ptr("sales"), Table: ptr("orders"), Mode: ptr(DataPolicyModeRestrictive),
		Subjects: row.Subjects, Expression: ptr("region IN ('EU', 'UK')"), Version: 1,
	}
	updResp, err := f.h.UpdateDataPolicy(ctx, UpdateDataPolicyRequestObject{Id: row.Id, Body: &update})
	if err != nil {
		t.Fatal(err)
	}
	updated, ok := updResp.(UpdateDataPolicy200JSONResponse)
	if !ok || updated.Version != 2 || *updated.Mode != DataPolicyModeRestrictive {
		t.Fatalf("update = %+v", updResp)
	}
	if resp, _ := f.h.UpdateDataPolicy(ctx, UpdateDataPolicyRequestObject{Id: row.Id, Body: &update}); resp == nil {
		t.Fatal("stale update returned nothing")
	} else if conflict, ok := resp.(UpdateDataPolicy409JSONResponse); !ok || conflict.Code != ErrorCodeVersionConflict {
		t.Fatalf("stale update = %+v, want 409 version_conflict", resp)
	}

	if resp, _ := f.h.DeleteDataPolicy(ctx, DeleteDataPolicyRequestObject{Id: bad.Id}); resp == nil {
		t.Fatal("delete returned nothing")
	} else if _, ok := resp.(DeleteDataPolicy204Response); !ok {
		t.Fatalf("delete = %+v", resp)
	}
	if resp, _ := f.h.GetDataPolicy(ctx, GetDataPolicyRequestObject{Id: bad.Id}); resp == nil {
		t.Fatal("get returned nothing")
	} else if _, ok := resp.(GetDataPolicy404JSONResponse); !ok {
		t.Fatalf("get after delete = %+v", resp)
	}
}

// TestDataPolicies_TagMasks: a mask by tag is authorable without a table or
// expression, a template is required, its name cannot clash with a column
// mask, and the preview expands it over the catalog's tagged and untagged
// columns (ADR 0033).
func TestDataPolicies_TagMasks(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin

	tagMask := func(name, tag string, template DataPolicyTemplate) CreateDataPolicyRequest {
		req := CreateDataPolicyRequest{
			Name: name, Kind: DataPolicyKindTagMask, Priority: ptr(int32(5)),
			Template: &template, Subjects: []DataPolicySubject{{Everyone: ptr(true)}},
		}
		if tag != "" {
			req.Tag = ptr(tag)
		}
		if template == DataPolicyTemplateConstant {
			req.ConstantValue = ptr("***")
		}
		return req
	}
	code, body, created := f.create(t, ctx, tagMask("mask-pii", "PII", DataPolicyTemplateConstant))
	if code != 201 || created.Validation != DataPolicyValidationValid ||
		created.Kind != DataPolicyKindTagMask || created.Tag == nil || *created.Tag != "pii" ||
		created.ConstantValue == nil || *created.ConstantValue != "***" ||
		created.Schema != "" || created.Table != "" || created.Expression != "" {
		t.Fatalf("create tag mask = %d %s %+v", code, body, created)
	}
	untagged := tagMask("hide-untagged", "", DataPolicyTemplateNull)
	untagged.Priority = ptr(int32(10))
	if code, body, _ := f.create(t, ctx, untagged); code != 201 {
		t.Fatalf("create no-tags mask = %d %s", code, body)
	}

	// A mask by tag uses the templates only and carries no target table.
	bad := tagMask("bad", "pii", DataPolicyTemplateCustom)
	if code, body, _ := f.create(t, ctx, bad); code != 422 || !strings.Contains(body, `"field":"template"`) {
		t.Fatalf("custom template = %d %s", code, body)
	}
	bad = tagMask("bad", "pii", DataPolicyTemplateConstant)
	bad.Schema = ptr("sales")
	if code, body, _ := f.create(t, ctx, bad); code != 422 || !strings.Contains(body, `"field":"schema"`) {
		t.Fatalf("tag mask with a table = %d %s", code, body)
	}
	bad = tagMask("bad", "pii", DataPolicyTemplateConstant)
	bad.Template = nil
	if code, body, _ := f.create(t, ctx, bad); code != 422 || !strings.Contains(body, `"field":"template"`) {
		t.Fatalf("tag mask without template = %d %s", code, body)
	}

	// A mask by tag and a column mask of the catalog cannot share a name.
	clash := CreateDataPolicyRequest{
		Name: "mask-pii", Kind: DataPolicyKindColumnMask, Schema: ptr("sales"), Table: ptr("orders"),
		Column: ptr("email"), Priority: ptr(int32(1)),
		Subjects: []DataPolicySubject{{Everyone: ptr(true)}}, Expression: ptr("'***'"),
	}
	if code, body, _ := f.create(t, ctx, clash); code != 409 || !strings.Contains(body, "name_in_use") {
		t.Fatalf("column mask with a tag mask's name = %d %s", code, body)
	}

	// Metadata: one table with tagged and untagged columns.
	now := time.Now().UTC()
	table := model.MetadataTable{
		ID: model.UUID(repo.NewUUID()), CatalogID: model.UUID(f.catalog.String()),
		Namespace: model.StringArray{"sales"}, Name: "orders", Kind: "table", Fingerprint: "fp",
		Properties: model.JSON(`{"tag.column.1":"pii","tag.column.2":"pii"}`), LastSeenAt: now, LastChangedAt: now,
	}
	if err := f.gdb.Create(&table).Error; err != nil {
		t.Fatal(err)
	}
	nullable := true
	for i, col := range []struct {
		name   string
		native string
		id     int64
	}{{"email", "string", 1}, {"name", "string", 2}, {"amount", "long", 3}} {
		row := model.MetadataColumn{
			TableID: table.ID, Ordinal: int32(i + 1), Name: model.Text(col.name), NativeType: col.native,
			TypeSystem: "iceberg", Nullable: &nullable, ColumnID: &col.id,
		}
		if err := f.gdb.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}

	got, ok := f.preview(t, ctx, previewFor(DataPolicySubject{Everyone: ptr(true)})).(PreviewCatalogDataPolicies200JSONResponse)
	if !ok || len(got.Draft.Tables) != 1 {
		t.Fatalf("preview = %+v", got)
	}
	table0 := got.Draft.Tables[0]
	masks := map[string]string{}
	for _, m := range table0.Masks {
		masks[m.Column] = m.Policy + "=" + m.Expression
	}
	if masks["email"] != "mask-pii='***'" || masks["name"] != "mask-pii='***'" ||
		masks["amount"] != "hide-untagged=NULL" {
		t.Fatalf("draft masks = %v", masks)
	}

	// Publishing expands the masks into the revision too.
	if resp, err := f.h.PublishCatalogDataPolicies(ctx, PublishCatalogDataPoliciesRequestObject{Id: f.catalog}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(PublishCatalogDataPolicies201JSONResponse); !ok {
		t.Fatalf("publish = %+v", resp)
	}
	after, _ := f.preview(t, ctx, previewFor(DataPolicySubject{Everyone: ptr(true)})).(PreviewCatalogDataPolicies200JSONResponse)
	if after.Published == nil || len(after.Published.Tables) != 1 || len(after.Published.Tables[0].Masks) != 3 {
		t.Fatalf("published preview = %+v", after.Published)
	}
}

// TestDataPolicies_TagMaskChanges: the changes response lists a mask by tag's
// declaration change even when it matches no column (the review token covers
// it too).
func TestDataPolicies_TagMaskChanges(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin
	tagMask := CreateDataPolicyRequest{
		Name: "mask-pii", Kind: DataPolicyKindTagMask, Tag: ptr("pii"), Priority: ptr(int32(5)),
		Template: ptr(DataPolicyTemplateConstant), ConstantValue: ptr("***"),
		Subjects: []DataPolicySubject{{Everyone: ptr(true)}},
	}
	code, body, created := f.create(t, ctx, tagMask)
	if code != 201 {
		t.Fatalf("create = %d %s", code, body)
	}
	read := func() GetCatalogDataPolicyChanges200JSONResponse {
		t.Helper()
		resp, err := f.h.GetCatalogDataPolicyChanges(ctx, GetCatalogDataPolicyChangesRequestObject{Id: f.catalog})
		if err != nil {
			t.Fatal(err)
		}
		out, ok := resp.(GetCatalogDataPolicyChanges200JSONResponse)
		if !ok {
			t.Fatalf("changes = %+v", resp)
		}
		return out
	}
	out := read()
	if len(out.Catalogs) != 1 || len(out.Catalogs[0].Policies) != 1 {
		t.Fatalf("changes = %+v, want the added tag mask", out.Catalogs)
	}
	added := out.Catalogs[0].Policies[0]
	if added.Change != DataPolicyChangeKindAdded || added.After == nil ||
		added.After.Kind != DataPolicyKindTagMask || added.After.Tag == nil || *added.After.Tag != "pii" ||
		added.After.Template == nil || *added.After.Template != DataPolicyTemplateConstant ||
		added.After.ConstantValue == nil || *added.After.ConstantValue != "***" {
		t.Fatalf("added = %+v", added)
	}
	if resp, err := f.h.PublishCatalogDataPolicies(ctx, PublishCatalogDataPoliciesRequestObject{Id: f.catalog}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(PublishCatalogDataPolicies201JSONResponse); !ok {
		t.Fatalf("publish = %+v", resp)
	}
	// Edit the tag: no column matches, so the expansion is unchanged; the
	// declaration change must still be listed.
	update := UpdateDataPolicyRequest{
		Name: "mask-pii", Kind: DataPolicyKindTagMask, Tag: ptr("secret"), Priority: ptr(int32(5)),
		Template: ptr(DataPolicyTemplateConstant), ConstantValue: ptr("***"),
		Subjects: []DataPolicySubject{{Everyone: ptr(true)}}, Version: 1,
	}
	if resp, err := f.h.UpdateDataPolicy(ctx, UpdateDataPolicyRequestObject{Id: created.Id, Body: &update}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(UpdateDataPolicy200JSONResponse); !ok {
		t.Fatalf("update = %+v", resp)
	}
	out = read()
	if len(out.Catalogs) != 1 || len(out.Catalogs[0].Policies) != 1 {
		t.Fatalf("changes after edit = %+v", out.Catalogs)
	}
	changed := out.Catalogs[0].Policies[0]
	if changed.Change != DataPolicyChangeKindChanged || !slices.Equal(changed.Fields, []DataPolicyChangeField{DataPolicyChangeFieldTag}) ||
		changed.Before.Tag == nil || *changed.Before.Tag != "pii" || changed.After.Tag == nil || *changed.After.Tag != "secret" {
		t.Fatalf("changed = %+v", changed)
	}
}

// TestDataPolicies_TagMaskEmptyConstant: an empty constant value is a valid
// mask and is reported as "", not null, in the policy and in the changes
// response.
func TestDataPolicies_TagMaskEmptyConstant(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin
	body := CreateDataPolicyRequest{
		Name: "empty-constant", Kind: DataPolicyKindTagMask, Tag: ptr("pii"), Priority: ptr(int32(1)),
		Template: ptr(DataPolicyTemplateConstant), ConstantValue: ptr(""),
		Subjects: []DataPolicySubject{{Everyone: ptr(true)}},
	}
	code, msg, created := f.create(t, ctx, body)
	if code != 201 {
		t.Fatalf("create = %d %s", code, msg)
	}
	if created.ConstantValue == nil || *created.ConstantValue != "" {
		t.Fatalf("constant_value = %v, want \"\"", created.ConstantValue)
	}
	resp, err := f.h.GetCatalogDataPolicyChanges(ctx, GetCatalogDataPolicyChangesRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	out, ok := resp.(GetCatalogDataPolicyChanges200JSONResponse)
	if !ok || len(out.Catalogs) != 1 || len(out.Catalogs[0].Policies) != 1 {
		t.Fatalf("changes = %+v", resp)
	}
	after := out.Catalogs[0].Policies[0].After
	if after == nil || after.ConstantValue == nil || *after.ConstantValue != "" {
		t.Fatalf("changes after = %+v, want constant_value \"\"", after)
	}
}

// TestDataPolicies_TypeCheckOnAnEngineThatAnswers: an engine that cannot be
// asked does not keep a policy pending while another engine serving the
// catalog can type-check it.
func TestDataPolicies_TypeCheckOnAnEngineThatAnswers(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := context.Background()
	f.h.engines = typedEngines{down: map[db.UUID]bool{f.engineID: true}}
	if code, body, row := f.create(t, f.admin, rowFilterBody("eu", "region = 'EU'")); code != 201 || row.Validation != DataPolicyValidationPending {
		t.Fatalf("with the only engine down = %d %s", code, body)
	}

	q := repo.New(f.gdb)
	first, err := q.GetEngineByID(ctx, f.engineID)
	if err != nil {
		t.Fatal(err)
	}
	engConn, err := q.CreateCatalogConnection(ctx, db.CreateCatalogConnectionParams{
		ID: repo.PGUUID(repo.NewUUID()), Name: "policies-engine-2", Type: "trino",
		Url: "http://trino-2.test", CreatedBy: first.CreatedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := q.CreateEngine(ctx, db.CreateEngineParams{
		Name: "policies_engine_2", Kind: "trino", Class: "federated", ConnectionID: engConn.ID,
		IdentityMode: "connection", CreatedBy: first.CreatedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := q.UpdateEngine(ctx, db.UpdateEngineParams{ID: second.ID, DataPolicies: &on}); err != nil {
		t.Fatal(err)
	}
	connector := "iceberg"
	binding := model.CatalogBinding{
		ID: model.UUID(repo.NewUUID()), CatalogID: model.UUID(uuid.UUID(f.catalog).String()), EngineID: model.UUID(second.ID.String()),
		EngineCatalogName: "lake", Connector: &connector, Mode: "managed", Enabled: true, LifecycleState: "active",
	}
	if err := f.gdb.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	if code, body, row := f.create(t, f.admin, rowFilterBody("us", "region = 'US'")); code != 201 || row.Validation != DataPolicyValidationValid {
		t.Fatalf("with a second engine up = %d %s", code, body)
	}
}

func TestDataPolicies_AuthoringRefusals(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)

	if code, _, _ := f.create(t, f.member, rowFilterBody("eu", "region = 'EU'")); code != 404 {
		t.Fatalf("a member who does not own the catalog = %d, want 404", code)
	}

	f.h.settings.DataPolicy.Enabled = false
	if code, body, _ := f.create(t, f.admin, rowFilterBody("eu", "region = 'EU'")); code != 409 || !strings.Contains(body, "data_policies_disabled") {
		t.Fatalf("deployment off = %d %s", code, body)
	}
	f.h.settings.DataPolicy.Enabled = true

	off := false
	if err := f.gdb.Model(&model.Engine{}).Where("id = ?", f.engineID.String()).Update("data_policies", off).Error; err != nil {
		t.Fatal(err)
	}
	if code, body, _ := f.create(t, f.admin, rowFilterBody("eu", "region = 'EU'")); code != 422 || !strings.Contains(body, "data_policies_unenforced") {
		t.Fatalf("engine without data policies = %d %s", code, body)
	}
}

// TestDataPolicies_ExternalIsReadOnly: with an external OPA
// (BALEIA_DATA_POLICIES=external) Baleia's own policies are kept but read-only
// (no create, update, delete, publish or rollback), the views stay available,
// and the mode is reported.
func TestDataPolicies_ExternalIsReadOnly(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin
	code, body, row := f.create(t, ctx, rowFilterBody("eu", "region = 'EU'"))
	if code != 201 {
		t.Fatalf("create = %d %s", code, body)
	}
	pubResp, err := f.h.PublishCatalogDataPolicies(ctx, PublishCatalogDataPoliciesRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	first, ok := pubResp.(PublishCatalogDataPolicies201JSONResponse)
	if !ok {
		t.Fatalf("publish = %+v", pubResp)
	}

	f.h.settings.DataPolicy.External = true

	if code, body, _ := f.create(t, ctx, rowFilterBody("uk", "region = 'UK'")); code != 409 || !strings.Contains(body, "data_policies_external") {
		t.Errorf("create = %d %s, want 409 data_policies_external", code, body)
	}
	update := UpdateDataPolicyRequest{
		Name: "eu", Kind: DataPolicyKindRowFilter, Schema: ptr("sales"), Table: ptr("orders"), Mode: ptr(DataPolicyModeRestrictive),
		Subjects: row.Subjects, Expression: ptr("region IN ('EU', 'UK')"), Version: 1,
	}
	if resp, err := f.h.UpdateDataPolicy(ctx, UpdateDataPolicyRequestObject{Id: row.Id, Body: &update}); err != nil {
		t.Fatal(err)
	} else if r, ok := resp.(UpdateDataPolicy409JSONResponse); !ok || r.Code != ErrorCodeDataPoliciesExternal {
		t.Errorf("update = %+v, want 409 data_policies_external", resp)
	}
	if resp, err := f.h.DeleteDataPolicy(ctx, DeleteDataPolicyRequestObject{Id: row.Id}); err != nil {
		t.Fatal(err)
	} else if r, ok := resp.(DeleteDataPolicy409JSONResponse); !ok || r.Code != ErrorCodeDataPoliciesExternal {
		t.Errorf("delete = %+v, want 409 data_policies_external", resp)
	}
	if resp, err := f.h.PublishCatalogDataPolicies(ctx, PublishCatalogDataPoliciesRequestObject{Id: f.catalog}); err != nil {
		t.Fatal(err)
	} else if r, ok := resp.(PublishCatalogDataPolicies409JSONResponse); !ok || r.Code != ErrorCodeDataPoliciesExternal {
		t.Errorf("publish = %+v, want 409 data_policies_external", resp)
	}
	if resp, err := f.h.RollbackDataPolicyRevision(ctx, RollbackDataPolicyRevisionRequestObject{Id: first.Id}); err != nil {
		t.Fatal(err)
	} else if r, ok := resp.(RollbackDataPolicyRevision409JSONResponse); !ok || r.Code != ErrorCodeDataPoliciesExternal {
		t.Errorf("rollback = %+v, want 409 data_policies_external", resp)
	}
	if resp, err := f.h.GetCatalogDataPolicyChanges(ctx, GetCatalogDataPolicyChangesRequestObject{Id: f.catalog}); err != nil {
		t.Fatal(err)
	} else if r, ok := resp.(GetCatalogDataPolicyChanges409JSONResponse); !ok || r.Code != ErrorCodeDataPoliciesExternal {
		t.Errorf("changes = %+v, want 409 data_policies_external", resp)
	}
	if resp, err := f.h.PreviewDataPolicyRollback(ctx, PreviewDataPolicyRollbackRequestObject{Id: first.Id}); err != nil {
		t.Fatal(err)
	} else if r, ok := resp.(PreviewDataPolicyRollback409JSONResponse); !ok || r.Code != ErrorCodeDataPoliciesExternal {
		t.Errorf("rollback preview = %+v, want 409 data_policies_external", resp)
	}

	listResp, err := f.h.ListCatalogDataPolicies(ctx, ListCatalogDataPoliciesRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	list, ok := listResp.(ListCatalogDataPolicies200JSONResponse)
	if !ok || !list.Enabled || list.Mode == nil || *list.Mode != DataPolicyGovernanceModeExternal {
		t.Errorf("list = %+v, want enabled and mode external", listResp)
	}
	if len(list.Policies) != 1 || list.Policies[0].AllowedActions == nil || len(*list.Policies[0].AllowedActions) != 0 {
		t.Errorf("policies in external mode advertise actions: %+v", list.Policies)
	}

	statusResp, err := f.h.GetDataPolicyStatus(ctx, GetDataPolicyStatusRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	status, ok := statusResp.(GetDataPolicyStatus200JSONResponse)
	if !ok || !status.Enabled || status.Mode == nil || *status.Mode != DataPolicyGovernanceModeExternal {
		t.Errorf("status = %+v, want enabled and mode external", statusResp)
	}
	// Baleia runs no OPA in external mode: the engine's OPA health is off.
	for _, e := range status.Engines {
		if e.Health != DataPolicyHealthDisabled {
			t.Errorf("engine %s health = %s, want disabled in external mode", e.EngineName, e.Health)
		}
	}

	// The preview stays readable: it evaluates the kept policies without data.
	previewResp, err := f.h.PreviewCatalogDataPolicies(ctx, PreviewCatalogDataPoliciesRequestObject{
		Id: f.catalog, Body: &DataPolicyPreviewRequest{Subject: DataPolicySubject{Everyone: ptr(true)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := previewResp.(PreviewCatalogDataPolicies200JSONResponse); !ok {
		t.Errorf("preview = %+v, want 200", previewResp)
	}
}

// TestDataPolicies_DeleteWhileOff: deleting a policy while data policies are
// off stays allowed, as before the external mode.
func TestDataPolicies_DeleteWhileOff(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	code, body, row := f.create(t, f.admin, rowFilterBody("eu", "region = 'EU'"))
	if code != 201 {
		t.Fatalf("create = %d %s", code, body)
	}
	f.h.settings.DataPolicy.Enabled = false
	resp, err := f.h.DeleteDataPolicy(f.admin, DeleteDataPolicyRequestObject{Id: row.Id})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.(DeleteDataPolicy204Response); !ok {
		t.Fatalf("delete while off = %+v, want 204", resp)
	}
}

func TestDataPolicies_PublishAndRollback(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin
	if code, body, _ := f.create(t, ctx, rowFilterBody("eu", "region = 'EU'")); code != 201 {
		t.Fatalf("create = %d %s", code, body)
	}

	publish := func(ctx context.Context) PublishCatalogDataPoliciesResponseObject {
		t.Helper()
		resp, err := f.h.PublishCatalogDataPolicies(ctx, PublishCatalogDataPoliciesRequestObject{Id: f.catalog})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	first, ok := publish(ctx).(PublishCatalogDataPolicies201JSONResponse)
	if !ok || !first.Published || first.Number != 1 || first.Reason != DataPolicyRevisionReasonPublish {
		t.Fatalf("publish = %+v", first)
	}
	if _, stored := f.objects.objects[datapolicy.BundleKey(uuid.UUID(first.Id))]; !stored {
		t.Fatal("the bundle was not stored")
	}
	listResp, _ := f.h.ListCatalogDataPolicies(ctx, ListCatalogDataPoliciesRequestObject{Id: f.catalog})
	if list := listResp.(ListCatalogDataPolicies200JSONResponse); list.Draft {
		t.Fatal("the catalog still has a draft after publishing")
	}

	// A trusted-owned DEFINER view over the policied table refuses the publish.
	f.views = datapolicy.ViewInspection{Views: []datapolicy.CatalogView{viewsql.Resolve([]string{"lake"}, connections.View{
		Namespace: connections.Namespace{"sales"}, Name: "v_all", Owner: "baleia_admin", SQL: "SELECT * FROM orders",
	})}}
	refused, ok := publish(ctx).(PublishCatalogDataPolicies422JSONResponse)
	if !ok || len(refused.Problems) != 1 || refused.Problems[0].Code != DataPolicyProblemTrustedDefinerView || refused.Code != ErrorCodeDataPolicyInvalid {
		t.Fatalf("publish with a trusted DEFINER view = %+v", refused)
	}
	viewsResp, err := f.h.ListCatalogDefinerViews(ctx, ListCatalogDefinerViewsRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	if views := viewsResp.(ListCatalogDefinerViews200JSONResponse); len(views) != 1 || !views[0].Trusted || views[0].Owner != "baleia_admin" {
		t.Fatalf("definer views = %+v", views)
	}
	f.views = datapolicy.ViewInspection{}

	// Only a global admin lists revisions and rolls back.
	if resp, _ := f.h.ListDataPolicyRevisions(f.member, ListDataPolicyRevisionsRequestObject{}); resp == nil {
		t.Fatal("no response")
	} else if denied, ok := resp.(ListDataPolicyRevisions403JSONResponse); !ok || !strings.Contains(denied.Message, "only an admin") {
		t.Fatalf("member revisions = %+v", resp)
	}
	second, ok := publish(ctx).(PublishCatalogDataPolicies201JSONResponse)
	if !ok {
		t.Fatal("second publish failed")
	}
	rollResp, err := f.h.RollbackDataPolicyRevision(ctx, RollbackDataPolicyRevisionRequestObject{Id: first.Id})
	if err != nil {
		t.Fatal(err)
	}
	rolled, ok := rollResp.(RollbackDataPolicyRevision201JSONResponse)
	if !ok || rolled.Reason != DataPolicyRevisionReasonRollback || rolled.SourceId == nil || *rolled.SourceId != first.Id {
		t.Fatalf("rollback = %+v", rollResp)
	}
	revResp, _ := f.h.ListDataPolicyRevisions(ctx, ListDataPolicyRevisionsRequestObject{})
	revisions := revResp.(ListDataPolicyRevisions200JSONResponse)
	if len(revisions) != 3 || revisions[0].Id != rolled.Id || !revisions[0].Published || revisions[1].Id != second.Id || revisions[1].Published {
		t.Fatalf("revisions = %+v", revisions)
	}

	// A rollback restores a catalog only while every engine that serves it
	// enforces data policies.
	if err := f.gdb.Model(&model.Engine{}).Where("id = ?", f.engineID.String()).Update("data_policies", false).Error; err != nil {
		t.Fatal(err)
	}
	rollResp, err = f.h.RollbackDataPolicyRevision(ctx, RollbackDataPolicyRevisionRequestObject{Id: first.Id})
	if err != nil {
		t.Fatal(err)
	}
	if refusedRoll, ok := rollResp.(RollbackDataPolicyRevision422JSONResponse); !ok || refusedRoll.Code != ErrorCodeDataPoliciesUnenforced {
		t.Fatalf("rollback over an unenforced binding = %+v", rollResp)
	}

	got := map[string]int{}
	for _, a := range f.audit.actions() {
		got[string(a)]++
	}
	if got["data_policy.publish"] != 3 || got["data_policy.rollback"] != 2 || got["data_policy.create"] != 1 {
		t.Fatalf("audit = %v", got)
	}
}

// TestDataPolicies_DefinerViewsOverPoliciesInForce: a policy deleted from the
// draft still applies until the next publish, and so do the DEFINER views
// over its table.
func TestDataPolicies_DefinerViewsOverPoliciesInForce(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin
	_, body, row := f.create(t, ctx, rowFilterBody("eu", "region = 'EU'"))
	if row.Id == (openapi_types.UUID{}) {
		t.Fatalf("create = %s", body)
	}
	if resp, err := f.h.PublishCatalogDataPolicies(ctx, PublishCatalogDataPoliciesRequestObject{Id: f.catalog}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(PublishCatalogDataPolicies201JSONResponse); !ok {
		t.Fatalf("publish = %+v", resp)
	}
	if resp, err := f.h.DeleteDataPolicy(ctx, DeleteDataPolicyRequestObject{Id: row.Id}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(DeleteDataPolicy204Response); !ok {
		t.Fatalf("delete = %+v", resp)
	}
	if resp, err := f.h.ListCatalogDataPolicies(ctx, ListCatalogDataPoliciesRequestObject{Id: f.catalog}); err != nil {
		t.Fatal(err)
	} else if list, ok := resp.(ListCatalogDataPolicies200JSONResponse); !ok || len(list.Policies) != 0 {
		t.Fatalf("draft after the delete = %+v, want no policy", resp)
	}
	f.views = datapolicy.ViewInspection{Views: []datapolicy.CatalogView{viewsql.Resolve([]string{"lake"}, connections.View{
		Namespace: connections.Namespace{"sales"}, Name: "v_all", Owner: "ana", SQL: "SELECT * FROM orders",
	})}}
	resp, err := f.h.ListCatalogDefinerViews(ctx, ListCatalogDefinerViewsRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	if views := resp.(ListCatalogDefinerViews200JSONResponse); len(views) != 1 || views[0].Owner != "ana" {
		t.Fatalf("definer views = %+v, want the view over the published policy's table", views)
	}

	// An engine that stopped enforcing data policies blocks the next publish,
	// not the policies in force.
	if err := f.gdb.Model(&model.Engine{}).Where("id = ?", f.engineID.String()).Update("data_policies", false).Error; err != nil {
		t.Fatal(err)
	}
	resp, err = f.h.ListCatalogDefinerViews(ctx, ListCatalogDefinerViewsRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	if views := resp.(ListCatalogDefinerViews200JSONResponse); len(views) != 1 || views[0].Owner != "ana" {
		t.Fatalf("definer views on an unenforced binding = %+v, want the view over the published policy's table", views)
	}
}

// TestDataPolicies_DefinerViewsOverPendingPolicies: an enabled draft policy
// counts before its type check ran, and a disabled one does not.
func TestDataPolicies_DefinerViewsOverPendingPolicies(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin
	f.h.engines = typedEngines{down: map[db.UUID]bool{f.engineID: true}}
	if code, body, row := f.create(t, ctx, rowFilterBody("eu", "region = 'EU'")); code != 201 || row.Validation != DataPolicyValidationPending {
		t.Fatalf("pending policy = %d %s", code, body)
	}
	off := rowFilterBody("off", "region = 'EU'")
	off.Table = ptr("customers")
	off.State = ptr(DataPolicyStateDisabled)
	if code, body, _ := f.create(t, ctx, off); code != 201 {
		t.Fatalf("disabled policy = %d %s", code, body)
	}
	f.views = datapolicy.ViewInspection{Views: []datapolicy.CatalogView{
		viewsql.Resolve([]string{"lake"}, connections.View{
			Namespace: connections.Namespace{"sales"}, Name: "v_orders", Owner: "ana", SQL: "SELECT * FROM orders",
		}),
		viewsql.Resolve([]string{"lake"}, connections.View{
			Namespace: connections.Namespace{"sales"}, Name: "v_customers", Owner: "bia", SQL: "SELECT * FROM customers",
		}),
	}}
	resp, err := f.h.ListCatalogDefinerViews(ctx, ListCatalogDefinerViewsRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	if views := resp.(ListCatalogDefinerViews200JSONResponse); len(views) != 1 || views[0].Owner != "ana" {
		t.Fatalf("definer views = %+v, want only the view over the pending policy's table", views)
	}
}

func TestDataPolicies_Status(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	status := func() DataPolicyStatus {
		t.Helper()
		resp, err := f.h.GetDataPolicyStatus(f.admin, GetDataPolicyStatusRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		out, ok := resp.(GetDataPolicyStatus200JSONResponse)
		if !ok {
			t.Fatalf("status = %+v", resp)
		}
		return DataPolicyStatus(out)
	}
	engineState := func(s DataPolicyStatus) DataPolicyEngineState {
		t.Helper()
		for _, e := range s.Engines {
			if e.EngineId == openapi_types.UUID(f.engineID.Bytes) {
				return e
			}
		}
		t.Fatalf("engine missing from %+v", s.Engines)
		return DataPolicyEngineState{}
	}
	s := status()
	if !s.Enabled || s.Published != nil || s.ExpectedPolicyDigest == nil {
		t.Fatalf("status = %+v", s)
	}
	if e := engineState(s); e.Health != DataPolicyHealthUnhealthy || e.Reason == nil || *e.Reason != datapolicy.UnhealthyNoReport {
		t.Fatalf("engine before any report = %+v", e)
	}
	if err := f.h.policies.RecordEngineStatus(context.Background(), datapolicy.EngineStatus{
		EngineID: uuid.UUID(f.engineID.Bytes), ReportedAt: time.Now(), ActiveRevision: "r1", PolicyDigest: *s.ExpectedPolicyDigest,
	}); err != nil {
		t.Fatal(err)
	}
	if e := engineState(status()); e.Health != DataPolicyHealthUnhealthy || e.Reason == nil || *e.Reason != datapolicy.UnhealthyUnknownRevision {
		t.Fatalf("engine reporting a revision Baleia did not store = %+v", e)
	}
	rev, err := f.h.policies.CreateRevision(context.Background(), datapolicy.NewRevision(datapolicy.ReasonPublish, []byte(`{}`), time.Now().Add(time.Hour), nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.h.policies.RecordEngineStatus(context.Background(), datapolicy.EngineStatus{
		EngineID: uuid.UUID(f.engineID.Bytes), ReportedAt: time.Now(), ActiveRevision: rev.ID.String(), PolicyDigest: *s.ExpectedPolicyDigest,
	}); err != nil {
		t.Fatal(err)
	}
	if e := engineState(status()); e.Health != DataPolicyHealthHealthy || e.ActiveRevision == nil || *e.ActiveRevision != rev.ID.String() {
		t.Fatalf("engine after a report = %+v", e)
	}
	if resp, _ := f.h.GetDataPolicyStatus(f.member, GetDataPolicyStatusRequestObject{}); resp == nil {
		t.Fatal("no response")
	} else if _, ok := resp.(GetDataPolicyStatus403JSONResponse); !ok {
		t.Fatalf("member status = %+v", resp)
	}
}

// TestDataPolicies_InspectViews reads a catalog's views through its Polaris
// connection: a DEFINER view comes back with its owner and what it reads,
// a view with SQL for another engine only is left out, and a catalog bound
// through a view-capable connector whose views cannot be read is reported.
func TestDataPolicies_InspectViews(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	polaris := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/catalog/v1/oauth/tokens":
			_, _ = io.WriteString(w, `{"access_token":"t","token_type":"bearer","expires_in":3600}`)
		case r.URL.Path == "/api/catalog/v1/config":
			_, _ = io.WriteString(w, `{"defaults":{},"overrides":{"prefix":"wh"}}`)
		case r.URL.Path == "/api/catalog/v1/wh/namespaces" && r.URL.Query().Get("parent") == "":
			_, _ = io.WriteString(w, `{"namespaces":[["sales"]]}`)
		case r.URL.Path == "/api/catalog/v1/wh/namespaces":
			_, _ = io.WriteString(w, `{"namespaces":[]}`)
		case r.URL.Path == "/api/catalog/v1/wh/namespaces/sales/views":
			_, _ = io.WriteString(w, `{"identifiers":[{"namespace":["sales"],"name":"v_spark"},{"namespace":["sales"],"name":"v_all"}]}`)
		case r.URL.Path == "/api/catalog/v1/wh/namespaces/sales/views/v_spark":
			_, _ = io.WriteString(w, `{"metadata":{"current-version-id":1,"versions":[{"version-id":1,
				"representations":[{"type":"sql","sql":"SELECT * FROM orders","dialect":"spark"}]}]}}`)
		case r.URL.Path == "/api/catalog/v1/wh/namespaces/sales/views/v_all":
			_, _ = io.WriteString(w, `{"metadata":{"current-version-id":1,"properties":{"trino.run-as-owner":"baleia_admin"},
				"versions":[{"version-id":1,"default-catalog":"lake","default-namespace":["sales"],
				"representations":[{"type":"sql","sql":"SELECT * FROM orders","dialect":"trino"}]}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(polaris.Close)

	kr, err := crypto.NewKeyring("data-policy-test-key-0123456789abcdef", "")
	if err != nil {
		t.Fatal(err)
	}
	f.h.keyring = kr
	var cat model.Catalog
	if err := f.gdb.Where("id = ?", f.catalog.String()).First(&cat).Error; err != nil {
		t.Fatal(err)
	}
	sealed, err := kr.Seal([]byte(`{"client_secret":"s"}`), catalogs.CredentialsAAD(repo.PGUUID(string(cat.ConnectionID))))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Model(&model.CatalogConnection{}).Where("id = ?", string(cat.ConnectionID)).Updates(map[string]any{
		"url": polaris.URL, "config": model.JSON(`{"url":"` + polaris.URL + `","client_id":"c"}`), "credentials_enc": sealed,
	}).Error; err != nil {
		t.Fatal(err)
	}

	inspection, err := f.h.inspectViews(context.Background())
	if err != nil {
		t.Fatalf("inspectViews: %v", err)
	}
	if len(inspection.Uninspectable) != 0 || len(inspection.Views) != 1 {
		t.Fatalf("inspection = %+v", inspection)
	}
	v := inspection.Views[0]
	if v.View.Owner != "baleia_admin" || len(v.Reads) != 1 || v.Reads[0] != datapolicy.NewTableName("lake", "sales", "orders") {
		t.Fatalf("view = %+v", v)
	}

	// A Hive catalog bound on the same engine has views Baleia cannot read.
	var source model.CatalogConnection
	if err := f.gdb.Where("id = ?", string(cat.ConnectionID)).First(&source).Error; err != nil {
		t.Fatal(err)
	}
	hive, err := repo.New(f.gdb).CreateCatalogConnection(context.Background(), db.CreateCatalogConnectionParams{
		ID: repo.PGUUID(repo.NewUUID()), Name: "policies-hive", Type: "hive", Url: "thrift://hms.test:9083",
		CreatedBy: repo.PGUUID(string(*source.CreatedBy)),
	})
	if err != nil {
		t.Fatal(err)
	}
	hms, warehouse, hiveConnector := model.Text("hms"), "hms", model.Text("hive")
	hiveCatalog := model.Catalog{
		ID: model.UUID(repo.NewUUID()), ConnectionID: model.UUID(repo.UUIDString(hive.ID)), Name: "hms",
		TrinoCatalogName: &hms, ClusterID: cat.ClusterID, Warehouse: &warehouse, Connector: &hiveConnector, Origin: "source",
	}
	if err := f.gdb.Create(&hiveCatalog).Error; err != nil {
		t.Fatal(err)
	}
	bindingConnector := "hive"
	if err := f.gdb.Create(&model.CatalogBinding{
		ID: model.UUID(repo.NewUUID()), CatalogID: hiveCatalog.ID, EngineID: model.UUID(f.engineID.String()),
		EngineCatalogName: "hms", Connector: &bindingConnector, Mode: "managed", Enabled: true, LifecycleState: "active",
	}).Error; err != nil {
		t.Fatal(err)
	}
	inspection, err = f.h.inspectViews(context.Background())
	if err != nil {
		t.Fatalf("inspectViews with a Hive catalog: %v", err)
	}
	if len(inspection.Uninspectable) != 1 || inspection.Uninspectable[0] != "hms" || len(inspection.Views) != 1 {
		t.Fatalf("inspection with a Hive catalog = %+v", inspection)
	}
}

// #1263: what a publish or a rollback changes is readable first, and the
// change that is made is the one that was read.
func TestDataPolicies_ChangesAndReview(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin
	if code, body, _ := f.create(t, ctx, rowFilterBody("eu", "region = 'EU'")); code != 201 {
		t.Fatalf("create = %d %s", code, body)
	}
	changes := func(ctx context.Context) GetCatalogDataPolicyChangesResponseObject {
		t.Helper()
		resp, err := f.h.GetCatalogDataPolicyChanges(ctx, GetCatalogDataPolicyChangesRequestObject{Id: f.catalog})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	read := func() DataPolicyChanges {
		t.Helper()
		got, ok := changes(ctx).(GetCatalogDataPolicyChanges200JSONResponse)
		if !ok {
			t.Fatal("changes were not served")
		}
		return DataPolicyChanges(got)
	}

	// A catalog manager reads this catalog's changes; a member reads nothing.
	switch changes(f.member).(type) {
	case GetCatalogDataPolicyChanges403JSONResponse, GetCatalogDataPolicyChanges404JSONResponse:
	default:
		t.Fatal("a member read the catalog's changes")
	}

	first := read()
	if first.Review == "" || len(first.Catalogs) != 1 || len(first.Catalogs[0].Policies) != 1 {
		t.Fatalf("changes = %+v", first)
	}
	added := first.Catalogs[0].Policies[0]
	if added.Change != DataPolicyChangeKindAdded || added.Before != nil || added.After == nil ||
		added.After.Name != "eu" || added.After.Expression != "region = 'EU'" || len(added.After.Subjects) != 1 {
		t.Fatalf("added policy = %+v", added)
	}
	if first.Catalogs[0].CatalogName == nil || *first.Catalogs[0].CatalogName != "lake" {
		t.Fatalf("catalog name = %v", first.Catalogs[0].CatalogName)
	}

	// The draft changes while the first answer is being read: publishing it
	// is refused, nothing is published, and the new answer publishes.
	row := func() DataPolicy {
		t.Helper()
		list, err := f.h.ListCatalogDataPolicies(ctx, ListCatalogDataPoliciesRequestObject{Id: f.catalog})
		if err != nil {
			t.Fatal(err)
		}
		return list.(ListCatalogDataPolicies200JSONResponse).Policies[0]
	}()
	update := UpdateDataPolicyRequest{
		Name: "eu", Kind: DataPolicyKindRowFilter, Schema: ptr("sales"), Table: ptr("orders"), Mode: ptr(DataPolicyModePermissive),
		Subjects: row.Subjects, Expression: ptr("region = 'US'"), Version: row.Version,
	}
	if resp, err := f.h.UpdateDataPolicy(ctx, UpdateDataPolicyRequestObject{Id: row.Id, Body: &update}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(UpdateDataPolicy200JSONResponse); !ok {
		t.Fatalf("update = %+v", resp)
	}
	publish := func(review *ReviewedDataPolicyChanges) PublishCatalogDataPoliciesResponseObject {
		t.Helper()
		resp, err := f.h.PublishCatalogDataPolicies(ctx, PublishCatalogDataPoliciesRequestObject{Id: f.catalog, Body: review})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	stale, ok := publish(&ReviewedDataPolicyChanges{Review: first.Review}).(PublishCatalogDataPolicies409JSONResponse)
	if !ok || stale.Code != ErrorCodeConcurrentChange {
		t.Fatalf("publishing a change that is no longer the draft = %+v", stale)
	}
	if len(f.objects.objects) != 0 {
		t.Fatal("a refused publish stored a bundle")
	}
	second := read()
	if second.Review == first.Review {
		t.Fatal("a different change has the same review")
	}
	rev1, ok := publish(&ReviewedDataPolicyChanges{Review: second.Review}).(PublishCatalogDataPolicies201JSONResponse)
	if !ok {
		t.Fatal("the reviewed change was not published")
	}
	if got := read(); len(got.Catalogs) != 0 {
		t.Fatalf("changes after publishing = %+v, want none", got)
	}

	// Editing a published policy lists the fields that differ, with both sides.
	update.Expression, update.Version = ptr("region = 'BR'"), row.Version+1
	if resp, err := f.h.UpdateDataPolicy(ctx, UpdateDataPolicyRequestObject{Id: row.Id, Body: &update}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(UpdateDataPolicy200JSONResponse); !ok {
		t.Fatalf("second update = %+v", resp)
	}
	edited := read()
	changed := edited.Catalogs[0].Policies[0]
	if changed.Change != DataPolicyChangeKindChanged || changed.Before == nil || changed.After == nil ||
		changed.Before.Expression != "region = 'US'" || changed.After.Expression != "region = 'BR'" ||
		len(changed.Fields) != 1 || changed.Fields[0] != DataPolicyChangeFieldExpression {
		t.Fatalf("changed policy = %+v", changed)
	}
	rev2, ok := publish(&ReviewedDataPolicyChanges{Review: edited.Review}).(PublishCatalogDataPolicies201JSONResponse)
	if !ok {
		t.Fatal("publish of the edit failed")
	}

	// A revision shows what it published, and two revisions compare.
	detailResp, err := f.h.GetDataPolicyRevision(ctx, GetDataPolicyRevisionRequestObject{Id: rev1.Id})
	if err != nil {
		t.Fatal(err)
	}
	detail, ok := detailResp.(GetDataPolicyRevision200JSONResponse)
	if !ok || detail.Revision.Id != rev1.Id || detail.Revision.Published || len(detail.Catalogs) != 1 ||
		len(detail.Catalogs[0].Policies) != 1 || detail.Catalogs[0].Policies[0].Expression != "region = 'US'" {
		t.Fatalf("revision detail = %+v", detailResp)
	}
	if resp, _ := f.h.GetDataPolicyRevision(f.member, GetDataPolicyRevisionRequestObject{Id: rev1.Id}); resp == nil {
		t.Fatal("no response")
	} else if _, ok := resp.(GetDataPolicyRevision403JSONResponse); !ok {
		t.Fatalf("a member read a revision: %+v", resp)
	}
	if resp, _ := f.h.GetDataPolicyRevision(ctx, GetDataPolicyRevisionRequestObject{Id: openapi_types.UUID(uuid.New())}); resp == nil {
		t.Fatal("no response")
	} else if _, ok := resp.(GetDataPolicyRevision404JSONResponse); !ok {
		t.Fatalf("an unknown revision: %+v", resp)
	}
	cmpResp, err := f.h.CompareDataPolicyRevisions(ctx, CompareDataPolicyRevisionsRequestObject{
		Id: rev2.Id, Params: CompareDataPolicyRevisionsParams{Against: &rev1.Id},
	})
	if err != nil {
		t.Fatal(err)
	}
	compared, ok := cmpResp.(CompareDataPolicyRevisions200JSONResponse)
	if !ok || len(compared.Catalogs) != 1 || compared.Catalogs[0].Policies[0].Change != DataPolicyChangeKindChanged {
		t.Fatalf("compare = %+v", cmpResp)
	}
	// Against nothing, the published revision is the base: rev2 itself differs by nothing.
	same, _ := f.h.CompareDataPolicyRevisions(ctx, CompareDataPolicyRevisionsRequestObject{Id: rev2.Id})
	if got, ok := same.(CompareDataPolicyRevisions200JSONResponse); !ok || len(got.Catalogs) != 0 {
		t.Fatalf("compare with the published revision = %+v", same)
	}
	if resp, _ := f.h.CompareDataPolicyRevisions(ctx, CompareDataPolicyRevisionsRequestObject{
		Id: rev2.Id, Params: CompareDataPolicyRevisionsParams{Against: ptr(openapi_types.UUID(uuid.New()))},
	}); resp == nil {
		t.Fatal("no response")
	} else if _, ok := resp.(CompareDataPolicyRevisions404JSONResponse); !ok {
		t.Fatalf("compare with an unknown revision: %+v", resp)
	}

	// A rollback shows every catalog and policy it changes, and rolls back
	// exactly that.
	preview := func(ctx context.Context, id openapi_types.UUID) PreviewDataPolicyRollbackResponseObject {
		t.Helper()
		resp, err := f.h.PreviewDataPolicyRollback(ctx, PreviewDataPolicyRollbackRequestObject{Id: id})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if _, ok := preview(f.member, rev1.Id).(PreviewDataPolicyRollback403JSONResponse); !ok {
		t.Fatal("a member previewed a rollback")
	}
	if _, ok := preview(ctx, openapi_types.UUID(uuid.New())).(PreviewDataPolicyRollback404JSONResponse); !ok {
		t.Fatal("a rollback to an unknown revision was previewed")
	}
	pre, ok := preview(ctx, rev1.Id).(PreviewDataPolicyRollback200JSONResponse)
	if !ok || pre.Review == "" || len(pre.Catalogs) != 1 || pre.Catalogs[0].Policies[0].Change != DataPolicyChangeKindChanged ||
		pre.Catalogs[0].Policies[0].After.Expression != "region = 'US'" {
		t.Fatalf("rollback preview = %+v", pre)
	}
	// Published meanwhile: the preview no longer describes the rollback.
	update.Expression, update.Version = ptr("region = 'AR'"), row.Version+2
	if resp, err := f.h.UpdateDataPolicy(ctx, UpdateDataPolicyRequestObject{Id: row.Id, Body: &update}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(UpdateDataPolicy200JSONResponse); !ok {
		t.Fatalf("third update = %+v", resp)
	}
	if _, ok := publish(nil).(PublishCatalogDataPolicies201JSONResponse); !ok {
		t.Fatal("a publish without a review must publish what is current")
	}
	roll := func(review string) RollbackDataPolicyRevisionResponseObject {
		t.Helper()
		resp, err := f.h.RollbackDataPolicyRevision(ctx, RollbackDataPolicyRevisionRequestObject{
			Id: rev1.Id, Body: &ReviewedDataPolicyChanges{Review: review},
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if staleRoll, ok := roll(pre.Review).(RollbackDataPolicyRevision409JSONResponse); !ok || staleRoll.Code != ErrorCodeConcurrentChange {
		t.Fatalf("rollback of a change that is no longer the one read = %+v", staleRoll)
	}
	fresh, ok := preview(ctx, rev1.Id).(PreviewDataPolicyRollback200JSONResponse)
	if !ok {
		t.Fatal("no fresh preview")
	}
	if _, ok := roll(fresh.Review).(RollbackDataPolicyRevision201JSONResponse); !ok {
		t.Fatal("the reviewed rollback failed")
	}
}

// TestDataPolicies_RegoDraft: save and read a catalog's hosted Rego draft; a
// missing field is 422, a stale version 409, and external mode keeps it
// read-only (ADR 0034).
func TestDataPolicies_RegoDraft(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin
	if resp, err := f.h.PutCatalogDataPolicyRego(ctx, PutCatalogDataPolicyRegoRequestObject{
		Id: f.catalog, Body: &PutCatalogDataPolicyRegoRequest{Policy: "package catalogs.lake"},
	}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(PutCatalogDataPolicyRego422JSONResponse); !ok {
		t.Fatalf("missing fields = %+v, want 422", resp)
	}
	body := &PutCatalogDataPolicyRegoRequest{
		Policy: "package catalogs.lake\n", Tests: ptr("package catalogs.lake\n"),
		TestUser: "u_test", ProtectedSchema: "sales", ProtectedTable: "orders",
	}
	resp, err := f.h.PutCatalogDataPolicyRego(ctx, PutCatalogDataPolicyRegoRequestObject{Id: f.catalog, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	saved, ok := resp.(PutCatalogDataPolicyRego200JSONResponse)
	if !ok || saved.Version != 1 || saved.Package != "catalogs.lake" || saved.Validation != DataPolicyRegoValidationPending {
		t.Fatalf("save = %+v, want pending version 1", resp)
	}
	get, err := f.h.GetCatalogDataPolicyRego(ctx, GetCatalogDataPolicyRegoRequestObject{Id: f.catalog})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := get.(GetCatalogDataPolicyRego200JSONResponse); !ok || got.Policy != "package catalogs.lake\n" || got.Version != 1 {
		t.Fatalf("get = %+v", get)
	}
	if resp, _ := f.h.PutCatalogDataPolicyRego(ctx, PutCatalogDataPolicyRegoRequestObject{Id: f.catalog, Body: body}); resp == nil {
		t.Fatal("no response")
	} else if r, ok := resp.(PutCatalogDataPolicyRego409JSONResponse); !ok || r.Code != ErrorCodeVersionConflict {
		t.Fatalf("stale = %+v", resp)
	}
	f.h.settings.DataPolicy.External = true
	if resp, _ := f.h.PutCatalogDataPolicyRego(ctx, PutCatalogDataPolicyRegoRequestObject{Id: f.catalog, Body: body}); resp == nil {
		t.Fatal("no response")
	} else if r, ok := resp.(PutCatalogDataPolicyRego409JSONResponse); !ok || r.Code != ErrorCodeDataPoliciesExternal {
		t.Fatalf("external = %+v", resp)
	}
}
