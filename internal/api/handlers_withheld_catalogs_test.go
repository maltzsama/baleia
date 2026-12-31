package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/content"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/execscope"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"
)

// withheldFixture is the following fixture with a workspace granted both
// catalogs, and a Trino engine that also serves sales.
type withheldFixture struct {
	*followingFixture
	gdb       *gorm.DB
	workspace db.UUID
	trino     db.UUID
	published uuid.UUID
}

func newWithheldFixture(t *testing.T) *withheldFixture {
	t.Helper()
	f := &withheldFixture{followingFixture: newFollowingFixture(t)}
	f.gdb = f.h.CatalogHandlers.store
	ctx := context.Background()
	team, err := repo.NewTeams(f.gdb).CreateTeam(ctx, db.CreateTeamParams{Name: "w", CreatedBy: f.owner})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.NewTeams(f.gdb).AddTeamMember(ctx, db.AddTeamMemberParams{TeamID: team.ID, UserID: f.owner, Role: "owner"}); err != nil {
		t.Fatal(err)
	}
	ws, err := f.q.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "w", Type: "shared", PolarisCatalogName: "w", OwnerTeamID: team.ID})
	if err != nil {
		t.Fatal(err)
	}
	f.workspace = ws.ID
	now := time.Now().UTC()
	for _, c := range []openapi_types.UUID{f.sales, f.ops} {
		f.create(t, &model.WorkspaceCatalogGrant{
			WorkspaceID: model.UUID(idString(ws.ID)), CatalogID: model.UUID(c.String()), GrantedBy: model.UUID(idString(f.owner)), GrantedAt: now,
		})
	}
	conn := f.connection(t, "trino")
	engine := &model.Engine{
		ID: model.UUID(uuid.NewString()), Name: "trino", Kind: "trino", Class: "federated",
		ConnectionID: model.UUID(conn.String()), DataPolicies: true, CreatedAt: now, UpdatedAt: now,
	}
	f.create(t, engine)
	f.create(t, &model.CatalogBinding{
		ID: model.UUID(uuid.NewString()), CatalogID: model.UUID(f.sales.String()), EngineID: engine.ID,
		EngineCatalogName: "sales_trino", Mode: "adopted", Enabled: true, LifecycleState: "active",
		CreatedAt: now, UpdatedAt: now, StateChangedAt: now,
	})
	f.trino = db.UUID{Bytes: uuid.MustParse(string(engine.ID)), Valid: true}
	return f
}

func (f *withheldFixture) create(t *testing.T, row any) {
	t.Helper()
	if err := f.gdb.Create(row).Error; err != nil {
		t.Fatal(err)
	}
}

// publish puts a row filter on the named catalogs in force, and on no other.
func (f *withheldFixture) publish(t *testing.T, catalogs ...openapi_types.UUID) {
	t.Helper()
	content := datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{}}
	for _, c := range catalogs {
		content.Catalogs[c.String()] = datapolicy.CatalogContent{
			Tables: map[string]map[string]*datapolicy.TablePolicies{"s": {"t": {}}},
		}
	}
	raw, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := repo.NewDataPolicies(f.gdb).PublishRevision(context.Background(),
		datapolicy.NewRevision(datapolicy.ReasonPublish, raw, time.Now().Add(time.Hour), nil), f.published)
	if err != nil {
		t.Fatal(err)
	}
	f.published = rev.ID
}

func (f *withheldFixture) targets(t *testing.T) []string {
	t.Helper()
	resp, err := f.h.ListWorkspaceTargets(f.admin, ListWorkspaceTargetsRequestObject{Id: openapi_types.UUID(f.workspace.Bytes)})
	got, ok := resp.(ListWorkspaceTargets200JSONResponse)
	if err != nil || !ok {
		t.Fatalf("targets = %#v, %v", resp, err)
	}
	var names []string
	for _, target := range got {
		names = append(names, target.EngineCatalogName)
	}
	slices.Sort(names)
	return names
}

type discardRows struct{}

func (discardRows) Begin(*arrow.Schema) error     { return nil }
func (discardRows) Write(arrow.RecordBatch) error { return nil }
func (discardRows) End(queryengine.Stats) error   { return nil }

func TestWithheldCatalog_OpenSession(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	f.stub.set(false, "wh_sales", "wh_ops")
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
	trino := execscope.For(f.q, f.workspace, f.trino)

	for _, step := range []struct {
		name      string
		published []openapi_types.UUID
		sqe       []string
	}{
		{"nothing published", nil, []string{"wh_ops", "wh_sales"}},
		{"sales has a policy", []openapi_types.UUID{f.sales}, []string{"wh_ops"}},
		{"policy removed", []openapi_types.UUID{}, []string{"wh_ops", "wh_sales"}},
	} {
		if step.published != nil {
			f.publish(t, step.published...)
		}
		if err := sess.Execute(ctx, "SELECT 1", queryengine.Callbacks{}, discardRows{}); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := f.stub.lastScope(); !slices.Equal(got, step.sqe) {
			t.Errorf("%s: signed scope = %v, want %v", step.name, got, step.sqe)
		}
		if got, err := trino(ctx); err != nil || !slices.Equal(got, []string{"sales_trino"}) {
			t.Errorf("%s: trino scope = %v, %v", step.name, got, err)
		}
	}
}

func TestWithheldCatalog_API(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	// on is the sqe engine's binding of a catalog, as its three reads show it.
	on := func(catalog openapi_types.UUID) CatalogBinding {
		t.Helper()
		byEngine, err := f.h.ListEngineBindings(f.admin, ListEngineBindingsRequestObject{Id: f.engine})
		if err != nil {
			t.Fatal(err)
		}
		byCatalog, err := f.h.ListCatalogBindings(f.admin, ListCatalogBindingsRequestObject{Id: catalog})
		if err != nil {
			t.Fatal(err)
		}
		var found []CatalogBinding
		for _, b := range byCatalog.(ListCatalogBindings200JSONResponse) {
			if b.EngineId == f.engine {
				found = append(found, b)
			} else if b.WithheldReason != nil {
				t.Errorf("trino binding withheld: %s", render(t, b))
			}
		}
		for _, b := range byEngine.(ListEngineBindings200JSONResponse) {
			if b.CatalogId == catalog {
				found = append(found, b)
			}
		}
		if len(found) != 2 {
			t.Fatalf("bindings of %s = %d, want one in each list", catalog, len(found))
		}
		one, err := f.h.GetCatalogBinding(f.admin, GetCatalogBindingRequestObject{Id: found[0].Id})
		if err != nil {
			t.Fatal(err)
		}
		got := CatalogBinding(one.(GetCatalogBinding200JSONResponse))
		for _, other := range found {
			if render(t, other) != render(t, got) {
				t.Errorf("one = %s, listed = %s", render(t, got), render(t, other))
			}
		}
		return got
	}
	f.publish(t, f.sales)
	if on(f.sales).WithheldReason == nil || on(f.ops).WithheldReason != nil {
		t.Error("only sales has a policy")
	}
	if got := f.targets(t); !slices.Equal(got, []string{"sales_trino", "wh_ops"}) {
		t.Errorf("targets = %v", got)
	}

	// The engine is not asked about a withheld catalog.
	asked := f.stub.statements.Load()
	resp, err := f.h.SyncCatalogBinding(f.admin, SyncCatalogBindingRequestObject{Id: on(f.sales).Id})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitSyncCatalogBindingResponse(rec); err != nil {
		t.Fatal(err)
	}
	code, body := rec.Code, rec.Body.String()
	if code != http.StatusConflict || !strings.Contains(body, `"withheld_reason":"data_policies"`) || !strings.Contains(body, "data_policies_unenforced") {
		t.Errorf("sync = %d %s", code, body)
	}
	if f.stub.statements.Load() != asked {
		t.Error("the engine was asked about a withheld catalog")
	}

	for body, want := range map[string]int{`{"data_policies":true}`: 422, `{"data_policies":false}`: 200} {
		resp, err := f.h.UpdateEngine(f.admin, UpdateEngineRequestObject{Id: f.engine, Body: request[UpdateEngineJSONRequestBody](t, body)})
		if err != nil {
			t.Fatal(err)
		}
		switch r := resp.(type) {
		case UpdateEngine200JSONResponse:
			if want != 200 || r.DataPolicies {
				t.Errorf("%s = 200, data_policies %v", body, r.DataPolicies)
			}
		case UpdateEngine422JSONResponse:
			if want != 422 || r.Fields == nil || (*r.Fields)[0].Field != "data_policies" {
				t.Errorf("%s = %s", body, render(t, r))
			}
		default:
			t.Errorf("%s = %#v", body, resp)
		}
	}

	// A policy is checked on the engines that apply it; a catalog that only a
	// following engine serves has none.
	for catalog, want := range map[openapi_types.UUID][]string{f.sales: {"sales_trino"}, f.ops: nil} {
		cat, err := f.q.GetCatalogByID(context.Background(), db.UUID{Bytes: catalog, Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		names, bindings, err := f.h.catalogNames(context.Background(), cat, db.CatalogConnection{Type: "polaris"})
		if want == nil {
			if !errors.Is(err, errPoliciesUnenforced) {
				t.Errorf("only sqe serves it: %v, %v", names, err)
			}
			continue
		}
		if err != nil || !slices.Equal(names, want) || len(bindings) != 1 {
			t.Errorf("names = %v, %d bindings, %v; want %v", names, len(bindings), err, want)
		}
	}
}

// The catalogs left out of the targets are listed apart, to members only.
func TestListWorkspaceWithheldCatalogs(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	f.publish(t, f.sales)
	list := func(ctx context.Context, workspace db.UUID) []string {
		t.Helper()
		resp, err := f.h.ListWorkspaceWithheldCatalogs(ctx, ListWorkspaceWithheldCatalogsRequestObject{Id: openapi_types.UUID(workspace.Bytes)})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := resp.(ListWorkspaceWithheldCatalogs404JSONResponse); ok {
			return []string{"not found"}
		}
		got := []string{}
		for _, c := range resp.(ListWorkspaceWithheldCatalogs200JSONResponse) {
			if c.CatalogId != f.sales || c.EngineId != f.engine {
				t.Errorf("withheld = %s", render(t, c))
			}
			got = append(got, c.CatalogName+" on "+c.EngineName)
		}
		return got
	}
	rows, err := f.q.ListWorkspaceTargets(context.Background(), f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	engine := rows[slices.IndexFunc(rows, func(r db.ListWorkspaceTargetsRow) bool { return r.EngineID.Bytes == f.engine })].EngineName
	want := []string{"sales on " + engine}

	ws, err := f.q.GetWorkspaceByID(f.admin, f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	viewer := f.member(t, "viewer@sqe.test", "member")
	if _, err := repo.NewTeams(f.gdb).AddTeamMember(f.admin, db.AddTeamMemberParams{TeamID: ws.OwnerTeamID, UserID: viewer.ID, Role: "member"}); err != nil {
		t.Fatal(err)
	}
	member := ctxAs(idString(viewer.ID), "member")
	if got := list(member, f.workspace); !slices.Equal(got, want) {
		t.Errorf("member = %v, want %v", got, want)
	}

	stranger := f.member(t, "stranger@sqe.test", "member")
	agent := context.WithValue(member, auth.ContextKeyActorKind, auth.ActorAgent)
	agent = context.WithValue(agent, auth.ContextKeyAgentID, uuid.NewString())
	for name, ctx := range map[string]context.Context{"stranger": ctxAs(idString(stranger.ID), "member"), "unbound agent": agent} {
		if got := list(ctx, f.workspace); !slices.Equal(got, []string{"not found"}) {
			t.Errorf("%s = %v", name, got)
		}
	}

	other, err := f.q.CreateWorkspace(context.Background(), db.CreateWorkspaceParams{Name: "other", Type: "shared", PolarisCatalogName: "other", OwnerTeamID: ws.OwnerTeamID})
	if err != nil {
		t.Fatal(err)
	}
	if got := list(member, other.ID); len(got) != 0 {
		t.Errorf("another workspace = %v", got)
	}

	// A disabled binding is no target, withheld or not.
	if err := f.gdb.Model(&model.CatalogBinding{}).Where("engine_id = ?", idString(db.UUID{Bytes: f.engine, Valid: true})).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	if got := list(member, f.workspace); len(got) != 0 {
		t.Errorf("disabled = %v", got)
	}
}

// TestExternalDataPolicies_WithholdsEveryCatalog: with an external OPA every
// catalog is withheld from an engine that does not ask an OPA (SQE, or a Trino
// engine with data_policies off), even without any published policy; a query on
// a withheld catalog fails with data_policies_unenforced. A Trino engine that
// asks it serves the catalog, and turning its data_policies off is allowed.
func TestExternalDataPolicies_WithholdsEveryCatalog(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	f.h.settings.DataPolicy.Enabled = true
	f.h.settings.DataPolicy.External = true
	f.q = repo.New(f.gdb, repo.WithDataPoliciesExternal(func() bool { return true }))
	ctx := context.Background()

	if got := f.targets(t); !slices.Equal(got, []string{"sales_trino"}) {
		t.Fatalf("targets = %v, want [sales_trino]", got)
	}

	// Turning the Trino engine's data_policies off is allowed: its catalogs are
	// withheld instead of the change refused.
	engineUUID := openapi_types.UUID(f.trino.Bytes)
	resp, err := f.h.UpdateEngine(f.admin, UpdateEngineRequestObject{Id: engineUUID, Body: request[UpdateEngineJSONRequestBody](t, `{"data_policies":false}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.(UpdateEngine200JSONResponse); !ok {
		t.Fatalf("turning data_policies off = %#v", resp)
	}
	if got := f.targets(t); len(got) != 0 {
		t.Fatalf("targets = %v, want none", got)
	}

	// Choosing the withheld Trino binding is data_policies_unenforced.
	ws, err := f.q.GetWorkspaceByID(ctx, f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	catalogID := f.sales
	if _, err := f.h.ResolveTarget(ctx, ws, &TargetRequest{CatalogId: &catalogID, EngineId: &engineUUID}); err == nil {
		t.Fatal("a withheld target resolved")
	} else if te, ok := asTargetError(err); !ok || string(te.code) != string(ErrorCodeDataPoliciesUnenforced) {
		t.Fatalf("error = %v, want data_policies_unenforced", err)
	}

	// Binding the catalog to the non-enforcing engine is allowed: the binding
	// stays and the catalog is withheld.
	cat, err := f.q.GetCatalogByID(ctx, db.UUID{Bytes: f.sales, Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := f.q.GetEngineByID(ctx, f.trino)
	if err != nil {
		t.Fatal(err)
	}
	if unenforced, err := f.h.policiesUnenforced(ctx, cat, eng); err != nil || unenforced {
		t.Fatalf("binding a catalog with an external OPA = %v, %v; want allowed", unenforced, err)
	}
}

// TestWithheldCatalog_PoliciedCatalogOnNonEnforcingFederatedEngine: in opa
// mode, a catalog with published policies bound to a federated engine that
// does not enforce them (a state an external mode allowed) is withheld from
// the targets and reports withheld_reason on its binding.
func TestWithheldCatalog_PoliciedCatalogOnNonEnforcingFederatedEngine(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	f.publish(t, f.sales)
	if err := f.gdb.Model(&model.Engine{}).Where("id = ?", idString(f.trino)).
		Update("data_policies", false).Error; err != nil {
		t.Fatal(err)
	}
	if got := f.targets(t); slices.Contains(got, "sales_trino") {
		t.Fatalf("targets = %v, want sales_trino withheld", got)
	}
	resp, err := f.h.ListCatalogBindings(f.admin, ListCatalogBindingsRequestObject{Id: f.sales})
	if err != nil {
		t.Fatal(err)
	}
	trino := openapi_types.UUID(f.trino.Bytes)
	var found bool
	for _, b := range resp.(ListCatalogBindings200JSONResponse) {
		if b.EngineId != trino {
			continue
		}
		found = true
		if b.WithheldReason == nil || *b.WithheldReason != CatalogBindingWithheldReasonDataPolicies {
			t.Errorf("trino binding = %s, want withheld_reason data_policies", render(t, b))
		}
	}
	if !found {
		t.Fatal("trino binding missing")
	}
}

// policyLater withholds every catalog from the second question on.
type policyLater struct {
	fakePolicyGuard
	asked *atomic.Int32
}

func (g policyLater) PolicyWithheld(context.Context) func(uuid.UUID) bool {
	withheld := g.asked.Add(1) > 1
	return func(uuid.UUID) bool { return withheld }
}

func TestWithheldCatalog_PublishedDuringACheck(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	f.stub.set(false, "wh_sales")
	rows, err := f.q.ListWorkspaceTargets(context.Background(), f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(rows, func(r db.ListWorkspaceTargetsRow) bool { return r.EngineCatalogName == "wh_sales" })
	id := openapi_types.UUID(rows[i].BindingID.Bytes)
	f.h.dataPolicies = policyLater{asked: new(atomic.Int32)}
	asked := f.stub.statements.Load()
	resp, err := f.h.SyncCatalogBinding(f.admin, SyncCatalogBindingRequestObject{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := resp.(SyncCatalogBinding409JSONResponse); !ok || got.LastErrorCode == nil || *got.LastErrorCode != string(ErrorCodeDataPoliciesUnenforced) {
		t.Errorf("sync = %s", render(t, resp))
	}
	if f.stub.statements.Load() != asked {
		t.Error("the engine was asked about a withheld catalog")
	}
}

// An import keeps the target of a saved query while its catalog is withheld.
func TestWithheldCatalog_ImportKeepsTheTarget(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	ctx := context.Background()
	space, err := f.q.GetDefaultSpace(ctx, f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := f.q.ListWorkspaceTargets(ctx, f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(rows, func(r db.ListWorkspaceTargetsRow) bool { return r.EngineCatalogName == "wh_sales" })
	target, schema := rows[i], "s"
	created, err := f.q.CreateSavedQuery(ctx, db.CreateSavedQueryParams{
		WorkspaceID: f.workspace, SpaceID: space.ID, CreatedBy: f.owner, UpdatedBy: f.owner,
		Name: "Revenue", Slug: "revenue", Sql: "SELECT 1", TargetBindingID: target.BindingID, TargetSchema: &schema,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.publish(t, f.sales)

	svc := content.New(f.q, f.q.TxContent)
	for i, engine := range []string{target.EngineName, ""} {
		sql := fmt.Sprintf("SELECT %d", i+2)
		report, err := svc.Import(ctx, content.ImportOptions{
			Dialect: dialect.NewRegistry().MustGet(dialect.Trino), WorkspaceID: f.workspace, SpaceID: space.ID, Actor: f.owner, Mode: content.ImportApply,
			Bundle: content.Bundle{Format: content.BundleFormat, FormatVersion: 1, Items: []content.BundleItem{{
				Kind: content.KindSavedQuery, Slug: "revenue", Name: "Revenue", SQL: sql,
				Target: &content.BundleTarget{Catalog: target.CatalogName, Engine: engine, Schema: &schema},
			}}},
		})
		if err != nil || !report.OK || len(report.Items) != 1 || len(report.Items[0].Warnings) != 0 {
			t.Fatalf("engine %q: import = %+v, %v", engine, report, err)
		}
		got, err := f.q.GetSavedQueryBySlug(ctx, db.GetSavedQueryBySlugParams{WorkspaceID: f.workspace, Slug: "revenue"})
		if err != nil || got.ID != created.ID || got.Sql != sql || got.TargetBindingID != target.BindingID || got.TargetSchema == nil || *got.TargetSchema != schema {
			t.Errorf("engine %q: %+v, %v", engine, got, err)
		}
	}
}

// authorsPolicies turns data policies on, so the fixture's admin can publish
// and roll them back.
func (f *withheldFixture) authorsPolicies(t *testing.T) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	h := f.h.DataPolicyHandlers
	h.settings.DataPolicy.Enabled = true
	h.publisher = &datapolicy.Publisher{
		Store: h.policies, Objects: &bundleObjects{}, Key: key, Lease: time.Hour, IdentityMode: "uuid",
	}
	h.views = func(context.Context) (datapolicy.ViewInspection, error) { return datapolicy.ViewInspection{}, nil }
}

// filterRows drafts a row filter on a catalog, already validated.
func (f *withheldFixture) filterRows(t *testing.T, catalog openapi_types.UUID, name string) datapolicy.Policy {
	t.Helper()
	p, err := repo.NewDataPolicies(f.gdb).Create(context.Background(), datapolicy.Policy{
		Name: name, Kind: datapolicy.KindRowFilter, Mode: datapolicy.ModePermissive,
		Target:     datapolicy.Target{CatalogID: catalog, Schema: "s", Table: "t"},
		Subjects:   []datapolicy.Subject{{Team: uuid.NewString()}},
		Expression: "region = 'EU'", Compiled: "region = 'EU'",
		State: datapolicy.StateEnabled, Validation: datapolicy.ValidationValid, CreatedBy: uuid.UUID(f.owner.Bytes),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestSharedWarehouse_Warned: the policy screen and the reviews name a pair from
// before the guard, publishing and rolling back go on, and SQE refuses the
// catalog without policies while Trino still serves it, whatever serves it.
func TestSharedWarehouse_Warned(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		sqe, trino bool
	}{
		{name: "no engine"},
		{name: "trino", trino: true},
		{name: "sqe", sqe: true},
		{name: "trino and sqe", sqe: true, trino: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newWithheldFixture(t)
			f.authorsPolicies(t)
			ops := model.UUID(f.ops.String())
			if !tt.sqe {
				if err := f.gdb.Where("catalog_id = ?", ops).Delete(&model.CatalogBinding{}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if tt.trino {
				now := time.Now().UTC()
				f.create(t, &model.CatalogBinding{
					ID: model.UUID(uuid.NewString()), CatalogID: ops, EngineID: model.UUID(idString(f.trino)),
					EngineCatalogName: "ops_trino", Mode: "adopted", Enabled: true, LifecycleState: "active",
					CreatedAt: now, UpdatedAt: now, StateChangedAt: now,
				})
			}
			publish := func() openapi_types.UUID {
				t.Helper()
				resp, err := f.h.PublishCatalogDataPolicies(f.admin, PublishCatalogDataPoliciesRequestObject{Id: f.sales})
				got, ok := resp.(PublishCatalogDataPolicies201JSONResponse)
				if err != nil || !ok {
					t.Fatalf("publish = %#v, %v", resp, err)
				}
				return got.Id
			}
			shared := func(step string, got []DataPolicySharedWarehouse, want ...DataPolicySharedWarehouse) {
				t.Helper()
				if got == nil || !slices.Equal(got, want) {
					t.Errorf("%s: shared_warehouses = %#v, want %v", step, got, want)
				}
			}
			listed := func(catalog openapi_types.UUID) []DataPolicySharedWarehouse {
				t.Helper()
				resp, err := f.h.ListCatalogDataPolicies(f.admin, ListCatalogDataPoliciesRequestObject{Id: catalog})
				got, ok := resp.(ListCatalogDataPolicies200JSONResponse)
				if err != nil || !ok {
					t.Fatalf("policies = %#v, %v", resp, err)
				}
				return got.SharedWarehouses
			}
			toPublish := func() []DataPolicySharedWarehouse {
				t.Helper()
				resp, err := f.h.GetCatalogDataPolicyChanges(f.admin, GetCatalogDataPolicyChangesRequestObject{Id: f.sales})
				got, ok := resp.(GetCatalogDataPolicyChanges200JSONResponse)
				if err != nil || !ok {
					t.Fatalf("changes = %#v, %v", resp, err)
				}
				return got.SharedWarehouses
			}
			toRollBack := func(revision openapi_types.UUID) []DataPolicySharedWarehouse {
				t.Helper()
				resp, err := f.h.PreviewDataPolicyRollback(f.admin, PreviewDataPolicyRollbackRequestObject{Id: revision})
				got, ok := resp.(PreviewDataPolicyRollback200JSONResponse)
				if err != nil || !ok {
					t.Fatalf("rollback preview = %#v, %v", resp, err)
				}
				return got.SharedWarehouses
			}
			// enforced asserts the only expression published for the policied catalog.
			enforced := func(step, want string) {
				t.Helper()
				_, content, err := f.h.publishedContent(f.admin)
				if err != nil {
					t.Fatal(err)
				}
				got := datapolicy.PoliciesOf(content.Catalogs[f.sales.String()])
				if len(got) != 1 || got[0].Expression != want {
					t.Errorf("%s: published policies = %+v, want %q", step, got, want)
				}
			}

			empty := publish()
			eu := f.filterRows(t, f.sales, "eu")
			first := publish()
			shared("alone", listed(f.sales))
			// As a release without the registration guard left it.
			if err := f.gdb.Model(&model.Catalog{}).Where("id = ?", ops).Update("warehouse", "wh_sales").Error; err != nil {
				t.Fatal(err)
			}

			pair := DataPolicySharedWarehouse{Catalog: "sales", Other: "ops"}
			shared("policied catalog", listed(f.sales), pair)
			shared("other catalog", listed(f.ops), pair)
			const tighter = "region = 'EU' AND amount < 100"
			eu.Expression, eu.Compiled = tighter, tighter
			if _, err := repo.NewDataPolicies(f.gdb).Update(context.Background(), eu, eu.Version); err != nil {
				t.Fatal(err)
			}
			shared("publish preview", toPublish(), pair)
			publish()
			enforced("tightened", tighter)
			shared("rollback preview", toRollBack(first), pair)
			shared("rollback preview to no policies", toRollBack(empty))
			compared, err := f.h.CompareDataPolicyRevisions(f.admin, CompareDataPolicyRevisionsRequestObject{Id: first})
			if got, ok := compared.(CompareDataPolicyRevisions200JSONResponse); err != nil || !ok {
				t.Fatalf("compare = %#v, %v", compared, err)
			} else {
				shared("comparison", got.SharedWarehouses)
			}
			rolled, err := f.h.RollbackDataPolicyRevision(f.admin, RollbackDataPolicyRevisionRequestObject{Id: first})
			if _, ok := rolled.(RollbackDataPolicyRevision201JSONResponse); err != nil || !ok {
				t.Fatalf("rollback = %#v, %v", rolled, err)
			}
			enforced("rolled back", "region = 'EU'")

			if tt.sqe {
				resp, err := f.h.RunQuery(f.admin, RunQueryRequestObject{Id: openapi_types.UUID(f.workspace.Bytes), Body: &RunQueryJSONRequestBody{
					Sql: "SELECT 1", Target: &TargetRequest{CatalogId: &f.ops, EngineId: &f.engine},
				}})
				if got, ok := resp.(RunQuery422JSONResponse); err != nil || !ok || got.Code != ErrorCodeDataPoliciesUnenforced {
					t.Errorf("statement on sqe = %#v, %v", resp, err)
				}
			}
			if tt.trino {
				ws, err := f.q.GetWorkspaceByID(context.Background(), f.workspace)
				if err != nil {
					t.Fatal(err)
				}
				engine := openapi_types.UUID(f.trino.Bytes)
				target, err := f.h.QueryHandlers.ResolveTarget(f.admin, ws, &TargetRequest{CatalogId: &f.ops, EngineId: &engine})
				if err != nil || target.EngineCatalog != "ops_trino" {
					t.Errorf("target on trino = %+v, %v", target, err)
				}
			}

			// Publishing the removal of the policies ends the pair.
			if _, err := repo.NewDataPolicies(f.gdb).Delete(context.Background(), eu.ID); err != nil {
				t.Fatal(err)
			}
			shared("preview of the removal", toPublish())
			publish()
			shared("removed", listed(f.ops))
		})
	}
}
