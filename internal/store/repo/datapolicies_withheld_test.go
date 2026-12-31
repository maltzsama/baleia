package repo

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
)

// follower binds the fixture's catalog to a new engine that follows the
// catalog's connection, and returns the engine's id.
func follower(t *testing.T, f *workbenchFixture) db.UUID {
	t.Helper()
	ctx := context.Background()
	var catalog model.Catalog
	if err := f.gdb.Where("id = ?", string(f.catalog)).First(&catalog).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	conn := model.CatalogConnection{
		ID: model.UUID(NewUUID()), Name: "follower", Type: "sqe", URL: "http://sqe.test", CreatedAt: now, UpdatedAt: now,
	}
	if err := f.gdb.Create(&conn).Error; err != nil {
		t.Fatal(err)
	}
	engine := model.Engine{
		ID: model.UUID(NewUUID()), Name: "sqe", Kind: "sqe", Class: "federated", ConnectionID: conn.ID,
		CatalogConnectionID: &catalog.ConnectionID, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.gdb.Create(&engine).Error; err != nil {
		t.Fatal(err)
	}
	if err := New(f.gdb).LockCatalogForUpdate(ctx, f.catalogID()); err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Create(&model.CatalogBinding{
		ID: model.UUID(NewUUID()), CatalogID: f.catalog, EngineID: engine.ID,
		EngineCatalogName: "lake", Mode: "adopted", CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	return PGUUID(string(engine.ID))
}

func TestDataPolicies_WithheldFromFollowingEngine(t *testing.T) {
	t.Parallel()
	f, r, catalogID, author := dataPolicyFixture(t)
	ctx := context.Background()
	sqe := follower(t, f)
	enforce(t, f, true)

	withheld := func(step string, want bool) {
		t.Helper()
		rows, err := f.r.ListWorkspaceTargets(ctx, f.wsID())
		if err != nil || len(rows) != 2 {
			t.Fatalf("%s: targets = %d rows, %v; want 2", step, len(rows), err)
		}
		for _, row := range rows {
			if expected := want && row.EngineID == sqe; row.PolicyWithheld != expected {
				t.Errorf("%s: %s withheld = %v, want %v", step, row.EngineName, row.PolicyWithheld, expected)
			}
		}
	}
	var published uuid.UUID
	publish := func(reason datapolicy.RevisionReason, content []byte) {
		t.Helper()
		rev, err := r.PublishRevision(ctx, datapolicy.NewRevision(reason, content, time.Now().Add(time.Hour), &author), published)
		if err != nil {
			t.Fatalf("%s: %v", reason, err)
		}
		published = rev.ID
	}

	if _, err := r.Create(ctx, rowFilter(catalogID, author, "eu")); err != nil {
		t.Fatal(err)
	}
	withheld("draft only", false)
	publish(datapolicy.ReasonPublish, policiedContent(t, catalogID, author))
	withheld("published", true)
	publish(datapolicy.ReasonPublish, []byte(`{"catalogs":{}}`))
	withheld("published empty", false)
	publish(datapolicy.ReasonRollback, policiedContent(t, catalogID, author))
	withheld("rolled back", true)
	publish(datapolicy.ReasonPublish, []byte(`{"catalogs":{}}`))
	// A re-issue locks nothing, so it can store content nobody can read.
	publish(datapolicy.ReasonReissue, []byte(`{"catalogs":{"not-an-id":{}}}`))
	withheld("unreadable revision", true)
	if !r.PolicyWithheld(ctx)(uuid.New()) {
		t.Error("an unreadable revision withholds every catalog")
	}
}

// TestDataPolicies_ExternalWithholdsEveryCatalog: with an external OPA every
// catalog is withheld from an engine that does not ask an OPA (SQE, or a Trino
// engine with data_policies off), whether it has policies or not, and a Trino
// engine that asks it reaches it.
func TestDataPolicies_ExternalWithholdsEveryCatalog(t *testing.T) {
	t.Parallel()
	f, _, _, _ := dataPolicyFixture(t)
	ctx := context.Background()
	sqe := follower(t, f)
	external := New(f.gdb, WithDataPoliciesExternal(func() bool { return true }))

	withheld := func(step string, trinoEnforces bool) {
		t.Helper()
		rows, err := external.ListWorkspaceTargets(ctx, f.wsID())
		if err != nil || len(rows) != 2 {
			t.Fatalf("%s: targets = %d rows, %v; want 2", step, len(rows), err)
		}
		for _, row := range rows {
			want := row.EngineID == sqe || !trinoEnforces
			if row.PolicyWithheld != want {
				t.Errorf("%s: %s withheld = %v, want %v", step, row.EngineName, row.PolicyWithheld, want)
			}
		}
	}
	enforce(t, f, true)
	withheld("trino enforces", true)
	enforce(t, f, false)
	withheld("trino does not enforce", false)
	dp := NewDataPolicies(f.gdb)
	dp.SetDataPoliciesExternal(func() bool { return true })
	if !dp.PolicyWithheld(ctx)(uuid.New()) {
		t.Error("with an external OPA a DataPolicies withholds every catalog")
	}
}

// directEngine creates a direct engine and its native catalog, grants the
// catalog to the fixture's workspace and binds it, returning both ids.
func directEngine(t *testing.T, f *workbenchFixture) (engine, catalog db.UUID) {
	t.Helper()
	now := time.Now().UTC()
	conn := model.CatalogConnection{
		ID: model.UUID(NewUUID()), Name: model.Text("pg-" + NewUUID()[:8]), Type: "postgresql",
		URL: "postgres://db.test", CreatedAt: now, UpdatedAt: now,
	}
	if err := f.gdb.Create(&conn).Error; err != nil {
		t.Fatal(err)
	}
	e := model.Engine{
		ID: model.UUID(NewUUID()), Name: model.Text("pg-" + NewUUID()[:8]), Kind: "postgresql", Class: "direct",
		ConnectionID: conn.ID, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.gdb.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	c := model.Catalog{
		ID: model.UUID(NewUUID()), ConnectionID: conn.ID, Name: model.Text("pgdb_" + NewUUID()[:8]),
		Origin: "native", CreatedAt: now, UpdatedAt: now,
	}
	if err := f.gdb.Create(&c).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Create(&model.CatalogBinding{
		ID: model.UUID(NewUUID()), CatalogID: c.ID, EngineID: e.ID,
		EngineCatalogName: "pgdb", Mode: "native", CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Create(&model.WorkspaceCatalogGrant{
		WorkspaceID: f.ws, CatalogID: c.ID, GrantedBy: f.owner, GrantedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	return PGUUID(string(e.ID)), PGUUID(string(c.ID))
}

// TestDataPolicies_ExternalNeverWithholdsDirectEngines: a direct engine's own
// database never went through OPA (ADR 0033), so external mode leaves it
// reachable.
func TestDataPolicies_ExternalNeverWithholdsDirectEngines(t *testing.T) {
	t.Parallel()
	f := newWorkbenchFixture(t)
	ctx := context.Background()
	engine, catalog := directEngine(t, f)
	external := New(f.gdb, WithDataPoliciesExternal(func() bool { return true }))
	rows, err := external.ListWorkspaceTargets(ctx, f.wsID())
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, row := range rows {
		if row.EngineID != engine {
			continue
		}
		found = true
		if row.PolicyWithheld || row.CatalogID != catalog {
			t.Errorf("direct engine row = %+v, want it reachable", row)
		}
	}
	if !found {
		t.Fatalf("direct engine target missing: %+v", rows)
	}
}

// TestDataPolicies_PoliciedCatalogStaysWithheldOnNonEnforcingEngine: in opa
// mode too, a catalog with published policies bound to a federated engine
// that does not enforce them (a state an external mode allowed) is withheld.
func TestDataPolicies_PoliciedCatalogStaysWithheldOnNonEnforcingEngine(t *testing.T) {
	t.Parallel()
	f, r, catalogID, author := dataPolicyFixture(t)
	ctx := context.Background()
	enforce(t, f, true)
	if _, err := r.PublishRevision(ctx, datapolicy.NewRevision(datapolicy.ReasonPublish,
		policiedContent(t, catalogID, author), time.Now().Add(time.Hour), &author), uuid.Nil); err != nil {
		t.Fatal(err)
	}
	enforce(t, f, false)
	rows, err := f.r.ListWorkspaceTargets(ctx, f.wsID())
	if err != nil || len(rows) != 1 {
		t.Fatalf("targets = %d, %v; want 1", len(rows), err)
	}
	if !rows[0].PolicyWithheld {
		t.Error("a catalog with published policies is not withheld from a federated engine that does not enforce them")
	}
}

// TestDataPolicies_TransactionsCarryTheExternalMode: a Repo built with the
// external option passes it to the stores bound to its transactions.
func TestDataPolicies_TransactionsCarryTheExternalMode(t *testing.T) {
	t.Parallel()
	f, _, _, _ := dataPolicyFixture(t)
	ctx := context.Background()
	enforce(t, f, false)
	opa, err := f.r.ListWorkspaceTargets(ctx, f.wsID())
	if err != nil || len(opa) != 1 || opa[0].PolicyWithheld {
		t.Fatalf("opa targets = %+v, %v; want one reachable", opa, err)
	}
	external := New(f.gdb, WithDataPoliciesExternal(func() bool { return true }))
	err = external.TxCatalogWrite(ctx, func(tx *Repo) error {
		rows, err := tx.ListWorkspaceTargets(ctx, f.wsID())
		if err != nil {
			return err
		}
		if len(rows) != 1 || !rows[0].PolicyWithheld {
			t.Errorf("transaction targets = %+v, want the catalog withheld", rows)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDataPolicies_FollowingEngineNeverEnforces(t *testing.T) {
	t.Parallel()
	f := newWorkbenchFixture(t)
	ctx := context.Background()
	sqe := follower(t, f)
	for _, tt := range []struct {
		engine   db.UUID
		on, want bool
	}{{sqe, true, false}, {sqe, false, false}, {f.engineID(), true, true}} {
		got, err := f.r.UpdateEngine(ctx, db.UpdateEngineParams{ID: tt.engine, DataPolicies: &tt.on})
		if err != nil || got.DataPolicies != tt.want {
			t.Errorf("%s set to %v = %v, %v; want %v", got.Name, tt.on, got.DataPolicies, err, tt.want)
		}
	}
}

// TestDataPolicies_PublishBesideFollowedCatalogWrites: a catalog write locks
// the following engines before the catalogs, so a publish, which holds the
// catalogs, must not lock those engines.
func TestDataPolicies_PublishBesideFollowedCatalogWrites(t *testing.T) {
	t.Parallel()
	f := newFollowFixture(t)
	ctx := context.Background()
	engine := f.engine("sqe")
	// The flag must not matter for an engine that follows a connection.
	if err := f.gdb.Model(&model.Engine{}).Where("id = ?", UUIDString(engine.ID)).Update("data_policies", false).Error; err != nil {
		t.Fatal(err)
	}
	content := datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{}}
	var catalogs []db.Catalog
	for _, name := range []string{"c0", "c1", "c2", "c3"} {
		c := f.catalog(f.source, name, name)
		catalogs = append(catalogs, c)
		content.Catalogs[UUIDString(c.ID)] = datapolicy.CatalogContent{
			Tables: map[string]map[string]*datapolicy.TablePolicies{"sales": {"orders": {}}},
		}
	}
	raw, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, c := range catalogs {
		wg.Go(func() {
			for i := range 20 {
				if err := f.r.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: c.ID, Enabled: i%2 == 1}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Go(func() {
		base := uuid.Nil
		for range 30 {
			rev, err := NewDataPolicies(f.gdb).PublishRevision(ctx,
				datapolicy.NewRevision(datapolicy.ReasonPublish, raw, time.Now().Add(time.Hour), nil), base)
			if err != nil {
				t.Errorf("publish: %v", err)
				return
			}
			base = rev.ID
		}
	})
	wg.Wait()
}

// An engine deleted while a publish runs is not one that does not enforce.
func TestDataPolicies_PublishBesideAnEngineDelete(t *testing.T) {
	t.Parallel()
	f, r, catalogID, author := dataPolicyFixture(t)
	ctx := context.Background()
	enforce(t, f, true)
	var once sync.Once
	err := f.gdb.Callback().Query().After("gorm:query").Register("delete_engine", func(tx *gorm.DB) {
		if tx.Statement.Table != "engines" || tx.Error != nil {
			return
		}
		once.Do(func() {
			if err := f.gdb.Where("id = ?", string(f.engine)).Delete(&model.Engine{}).Error; err != nil {
				t.Error(err)
			}
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.PublishRevision(ctx, datapolicy.NewRevision(datapolicy.ReasonPublish, policiedContent(t, catalogID, author), time.Now().Add(time.Hour), &author), uuid.Nil); err != nil {
		t.Errorf("publish: %v", err)
	}
	if rows, err := f.r.ListWorkspaceTargets(ctx, f.wsID()); err != nil || len(rows) != 0 {
		t.Errorf("%d targets, %v; the engine was not deleted", len(rows), err)
	}
}
