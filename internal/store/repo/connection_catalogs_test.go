package repo

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
	"gorm.io/gorm"
)

type followFixture struct {
	t      *testing.T
	gdb    *gorm.DB
	r      *Repo
	source db.UUID
}

func newFollowFixture(t *testing.T) *followFixture {
	t.Helper()
	gdb := testdb.New(t)
	f := &followFixture{t: t, gdb: gdb, r: New(gdb)}
	f.source = f.connection("polaris")
	return f
}

// newSharedFollowFixture is a followFixture whose source may register several
// catalogs on one warehouse, as a Polaris connection may not.
func newSharedFollowFixture(t *testing.T) *followFixture {
	t.Helper()
	f := newFollowFixture(t)
	f.source = f.connection("lakekeeper")
	return f
}

func (f *followFixture) connection(kind string) db.UUID {
	f.t.Helper()
	id := db.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := f.r.CreateCatalogConnection(context.Background(), db.CreateCatalogConnectionParams{
		ID: id, Name: kind + " " + UUIDString(id), Type: kind, Url: "http://" + kind + ".test", Config: []byte(`{}`),
	}); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func followingEngineParams(name string, conn, source db.UUID) db.CreateEngineParams {
	return db.CreateEngineParams{
		Name: name, Kind: "sqe", Class: "federated", IdentityMode: "per_user",
		ConnectionID: conn, CatalogConnectionID: source,
	}
}

func (f *followFixture) engine(name string) db.Engine {
	f.t.Helper()
	e, err := f.r.CreateEngine(context.Background(), followingEngineParams(name, f.connection("sqe"), f.source))
	if err != nil {
		f.t.Fatal(err)
	}
	return e
}

func catalogParams(conn db.UUID, name, warehouse string) db.CreateCatalogParams {
	return db.CreateCatalogParams{ConnectionID: conn, Name: name, Warehouse: &warehouse, Connector: strPtr("iceberg")}
}

// catalog creates a catalog, later than every earlier one.
func (f *followFixture) catalog(conn db.UUID, name, warehouse string) db.Catalog {
	f.t.Helper()
	time.Sleep(5 * time.Millisecond)
	c, err := f.r.CreateCatalog(context.Background(), catalogParams(conn, name, warehouse))
	if err != nil {
		f.t.Fatalf("create %s: %v", name, err)
	}
	return c
}

func (f *followFixture) update(c db.Catalog, name, warehouse string) {
	f.t.Helper()
	if _, err := f.r.UpdateCatalog(context.Background(), db.UpdateCatalogParams{
		ID: c.ID, Name: name, Description: strPtr("about " + name), Warehouse: &warehouse, Connector: c.Connector,
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *followFixture) enable(c db.Catalog, on bool) {
	f.t.Helper()
	if err := f.r.SetCatalogEnabled(context.Background(), db.SetCatalogEnabledParams{ID: c.ID, Enabled: on}); err != nil {
		f.t.Fatal(err)
	}
}

// want asserts the engine's bindings, as catalog name to engine catalog name,
// with "off " before the name of a disabled one.
func (f *followFixture) want(step string, engine db.Engine, want map[string]string) {
	f.t.Helper()
	rows, err := f.r.ListBindingsByEngine(context.Background(), engine.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	got := map[string]string{}
	for _, b := range rows {
		c, err := f.r.GetCatalogByID(context.Background(), b.CatalogID)
		if err != nil {
			f.t.Fatal(err)
		}
		got[c.Name] = map[bool]string{false: "off "}[b.Enabled] + b.EngineCatalogName
	}
	if !maps.Equal(got, want) {
		f.t.Errorf("%s: bindings = %v, want %v", step, got, want)
	}
}

func TestFollowingEngine_SharesTheLogicalCatalog(t *testing.T) {
	t.Parallel()
	f := newFollowFixture(t)
	ctx := context.Background()
	sales := f.catalog(f.source, "Sales", "wh_sales")
	// SQE binds before Trino does, and its name sorts first: neither makes it
	// the catalog's default.
	sqe := f.engine("a-sqe")
	trino, err := f.r.CreateEngine(ctx, db.CreateEngineParams{
		Name: "z-trino", Kind: "trino", Class: "federated", IdentityMode: "impersonation", ConnectionID: f.connection("trino"),
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := f.r.CreateManagedBinding(ctx, db.CreateManagedBindingParams{
		CatalogID: sales.ID, EngineID: trino.ID, EngineCatalogName: "sales", Connector: strPtr("iceberg"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Model(&model.CatalogBinding{}).Where("engine_id = ?", UUIDString(trino.ID)).
		Update("lifecycle_state", "active").Error; err != nil {
		t.Fatal(err)
	}

	catalogs, err := f.r.ListCatalogsByConnection(ctx, f.source)
	if err != nil || len(catalogs) != 1 {
		t.Fatalf("catalogs = %+v, %v; want the one both engines use", catalogs, err)
	}
	bindings, err := f.r.ListBindingsByCatalog(ctx, sales.ID)
	if err != nil || len(bindings) != 2 {
		t.Fatalf("bindings = %+v, %v", bindings, err)
	}
	if b := bindings[0]; b.EngineID != sqe.ID || b.Mode != "adopted" || b.LifecycleState != "active" || !b.Enabled ||
		b.Connector == nil || *b.Connector != "iceberg" || b.EngineCatalogName != "wh_sales" {
		t.Errorf("follower binding = %+v", b)
	}

	owner := createAPIKeyUser(t, f.gdb, "follow-owner@example.test")
	ws, err := f.r.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "w", Type: "personal", OwnerUserID: PGUUID(string(owner.ID))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.UpsertWorkspaceCatalogGrant(ctx, db.UpsertWorkspaceCatalogGrantParams{
		WorkspaceID: ws.ID, CatalogID: sales.ID, GrantedBy: PGUUID(string(owner.ID)),
	}); err != nil {
		t.Fatal(err)
	}
	targets, err := f.r.ListWorkspaceTargets(ctx, ws.ID)
	if err != nil || len(targets) != 2 || targets[0].EngineID != trino.ID || targets[0].EngineFollowsConnection || !targets[1].EngineFollowsConnection {
		t.Errorf("targets = %+v, %v; want Trino first", targets, err)
	}
	shown, err := f.r.GetCatalogBindingForDisplay(ctx, db.GetCatalogBindingForDisplayParams{CatalogID: sales.ID})
	if err != nil || shown.EngineKind != "trino" {
		t.Errorf("display binding = %+v, %v", shown, err)
	}
	listed, err := f.r.metadataBindings(f.gdb, []string{UUIDString(sales.ID)})
	if got := listed[UUIDString(sales.ID)]; err != nil || len(got) != 2 || got[0].EngineKind != "trino" {
		t.Errorf("metadata bindings = %+v, %v", listed, err)
	}
	dests, err := f.r.ListRetrieverDestinations(ctx, ws.ID)
	if err != nil || len(dests) != 1 || dests[0].EngineID != trino.ID {
		t.Errorf("retriever destinations = %+v, %v; want Trino only", dests, err)
	}
}

func TestFollowingEngine_FollowsTheCatalogs(t *testing.T) {
	t.Parallel()
	f := newFollowFixture(t)
	ctx := context.Background()
	other := f.connection("polaris")
	old := f.catalog(f.source, "old", "wh_old")
	f.catalog(other, "elsewhere", "wh_elsewhere")
	// Never a binding name: one is a list to the catalog scope, one too long.
	f.catalog(f.source, "listed", "a,b")
	f.catalog(f.source, "long", fmt.Sprintf("%0129d", 0))
	first, second := f.engine("first"), f.engine("second")
	f.want("engine after the catalogs", first, map[string]string{"old": "wh_old"})

	added := f.catalog(f.source, "new", "wh_new")
	both := map[string]string{"old": "wh_old", "new": "wh_new"}
	f.want("catalog added", first, both)
	f.want("catalog added", second, both)

	f.enable(old, false)
	f.want("catalog disabled", first, map[string]string{"new": "wh_new"})
	f.enable(old, true)
	f.want("catalog enabled again", first, both)

	before, err := f.r.ListBindingsByCatalog(ctx, added.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.update(added, "renamed", "wh_new")
	after, err := f.r.ListBindingsByCatalog(ctx, added.ID)
	if err != nil || len(after) != 2 || after[0].ID != before[0].ID || after[0].EngineCatalogName != "wh_new" {
		t.Errorf("display name changed: bindings = %+v, %v", after, err)
	}
	f.update(added, "renamed", "wh_moved")
	moved := map[string]string{"old": "wh_old", "renamed": "wh_moved"}
	f.want("warehouse changed", first, moved)
	f.want("warehouse changed", second, moved)

	if err := f.r.DeleteCatalog(ctx, added.ID); err != nil {
		t.Fatal(err)
	}
	f.want("catalog removed", second, map[string]string{"old": "wh_old"})
}

func TestFollowingEngine_SharedWarehouse(t *testing.T) {
	t.Parallel()
	f := newSharedFollowFixture(t)
	engine := f.engine("sqe")
	older := f.catalog(f.source, "older", "wh")
	newer := f.catalog(f.source, "newer", "WH")
	f.want("second catalog of a warehouse", engine, map[string]string{"older": "wh"})
	f.enable(older, false)
	f.want("holder disabled", engine, map[string]string{"newer": "WH"})
	f.enable(older, true)
	f.want("holder keeps the name", engine, map[string]string{"newer": "WH"})
	f.update(newer, "newer", "own")
	f.want("holder changed warehouse", engine, map[string]string{"older": "wh", "newer": "own"})
	f.update(newer, "newer", "wh")
	f.want("back to a taken warehouse", engine, map[string]string{"older": "wh"})
	if err := f.r.DeleteCatalog(context.Background(), older.ID); err != nil {
		t.Fatal(err)
	}
	f.want("holder removed", engine, map[string]string{"newer": "wh"})

	// An engine registered over the pair picks the oldest.
	f.catalog(f.source, "third", "wh")
	f.want("late engine", f.engine("late"), map[string]string{"newer": "wh"})
}

func TestFollowingEngine_TakenOffByAnAdministrator(t *testing.T) {
	t.Parallel()
	f := newSharedFollowFixture(t)
	engine := f.engine("sqe")
	other := f.catalog(f.source, "other", "wh_other")
	off := f.catalog(f.source, "off", "wh")
	if err := f.gdb.Model(&model.CatalogBinding{}).Where("catalog_id = ?", UUIDString(off.ID)).
		Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	f.update(off, "off", "wh")
	f.enable(off, true)
	f.want("catalog written", engine, map[string]string{"other": "wh_other", "off": "off wh"})
	f.update(off, "off", "wh2")
	f.want("warehouse changed", engine, map[string]string{"other": "wh_other", "off": "off wh2"})
	f.update(off, "off", "wh_other")
	f.want("warehouse taken", engine, map[string]string{"other": "wh_other", "off": "off wh2"})
	f.catalog(f.source, "wants", "wh2")
	f.want("old name stays held", engine, map[string]string{"other": "wh_other", "off": "off wh2"})
	f.update(other, "other", "elsewhere")
	f.want("new name freed", engine, map[string]string{"other": "elsewhere", "off": "off wh_other", "wants": "wh2"})
	// A disabled catalog keeps what was taken off, while nothing wants the name.
	f.enable(off, false)
	f.want("catalog disabled", engine, map[string]string{"other": "elsewhere", "off": "off wh_other", "wants": "wh2"})
	f.enable(off, true)
	f.want("catalog enabled again", engine, map[string]string{"other": "elsewhere", "off": "off wh_other", "wants": "wh2"})
	f.enable(off, false)
	f.update(other, "other", "wh_other")
	f.want("name wanted", engine, map[string]string{"other": "wh_other", "wants": "wh2"})
}

// TestFollowingEngine_CheckedStatus: only an engine that follows a connection
// takes the status of an adopted binding from what was observed of it.
func TestFollowingEngine_CheckedStatus(t *testing.T) {
	t.Parallel()
	f := newFollowFixture(t)
	ctx := context.Background()
	sqe := f.engine("sqe")
	sales := f.catalog(f.source, "sales", "wh")
	trino, err := f.r.CreateEngine(ctx, db.CreateEngineParams{
		Name: "trino", Kind: "trino", Class: "federated", IdentityMode: "impersonation", ConnectionID: f.connection("trino"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.r.UpsertAdoptedBinding(ctx, db.UpsertAdoptedBindingParams{CatalogID: sales.ID, EngineID: trino.ID, EngineCatalogName: "wh"}); err != nil {
		t.Fatal(err)
	}
	want := func(step, followed string) {
		t.Helper()
		rows, err := f.r.ListBindingsByCatalog(ctx, sales.ID)
		if err != nil {
			t.Fatal(err)
		}
		batched, err := f.r.ListBindingStatusByCatalog(ctx, sales.ID)
		if err != nil || len(batched) != 2 || len(rows) != 2 {
			t.Fatalf("%s: statuses = %+v, %v", step, batched, err)
		}
		for _, b := range rows {
			expect := "synced" // Trino, whatever was observed
			if b.EngineID == sqe.ID {
				expect = followed
			}
			one, err := f.r.GetBindingStatus(ctx, b.ID)
			if err != nil || one.SyncStatus != expect || one.NotOnEngine != (expect == "error") {
				t.Errorf("%s: single = %+v, %v; want %s", step, one, err, expect)
			}
			if !slices.Contains(batched, one) {
				t.Errorf("%s: batched = %+v, want %+v in it", step, batched, one)
			}
		}
	}
	observe := func(name string, absent bool) {
		t.Helper()
		for _, e := range []db.Engine{sqe, trino} {
			if err := f.r.UpsertEngineCatalogObservation(ctx, db.UpsertEngineCatalogObservationParams{
				EngineID: e.ID, CatalogName: name, Mode: "adopted", Absent: absent,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	want("never checked", "pending")
	observe("wh", true)
	want("absent", "error")
	observe("wh", false)
	want("present", "synced")
	observe("wh", true)
	want("gone", "error")
}

// takeOff disables a catalog's only binding and gives it an id, which decides
// the order the bindings are read in.
func (f *followFixture) takeOff(c db.Catalog, id string) {
	f.t.Helper()
	if err := f.gdb.Model(&model.CatalogBinding{}).Where("catalog_id = ?", UUIDString(c.ID)).
		Updates(map[string]any{"enabled": false, "id": id}).Error; err != nil {
		f.t.Fatal(err)
	}
}

func TestFollowingEngine_RenameBesideACatalogNamedAsABinding(t *testing.T) {
	t.Parallel()
	const id = "00000000-0000-4000-8000-000000000001"
	f := newSharedFollowFixture(t)
	engine := f.engine("sqe")
	off := f.catalog(f.source, "off", "old")
	holder := f.catalog(f.source, "holder", "held")
	f.takeOff(off, id)
	f.update(off, "off", "held")
	f.catalog(f.source, "id", id)
	f.update(holder, "holder", "new")
	f.want("two renamed", engine, map[string]string{"off": "off held", "holder": "new", "id": id})
}

func TestFollowingEngine_NamesFreedInAChain(t *testing.T) {
	t.Parallel()
	f := newSharedFollowFixture(t)
	engine := f.engine("sqe")
	first, second := f.catalog(f.source, "first", "x"), f.catalog(f.source, "second", "y")
	holder := f.catalog(f.source, "holder", "z")
	f.takeOff(first, "00000000-0000-4000-8000-000000000001")
	f.takeOff(second, "00000000-0000-4000-8000-000000000002")
	f.update(first, "first", "y")
	f.update(second, "second", "z")
	f.catalog(f.source, "waiting", "x")
	f.want("all wait", engine, map[string]string{"first": "off x", "second": "off y", "holder": "z"})
	f.update(holder, "holder", "q")
	f.want("holder moved", engine, map[string]string{"first": "off y", "second": "off z", "holder": "q", "waiting": "x"})
}

// TestFollowingEngine_ConcurrentWrites holds one write open and runs the other
// against it: whichever commits second must see the first.
func TestFollowingEngine_ConcurrentWrites(t *testing.T) {
	t.Parallel()
	f := newSharedFollowFixture(t)
	ctx := context.Background()

	// race runs second while first's transaction is open.
	race := func(first func(*Repo) error, second func() error) {
		t.Helper()
		var wg sync.WaitGroup
		done := make(chan error, 1)
		err := f.r.TxCatalogWrite(ctx, func(tx *Repo) error {
			if err := first(tx); err != nil {
				return err
			}
			wg.Go(func() { done <- second() })
			select {
			case err := <-done:
				done <- err
				return nil
			case <-time.After(300 * time.Millisecond):
				return nil
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}

	var engine db.Engine
	engineConn := f.connection("sqe")
	race(func(tx *Repo) error {
		_, err := tx.CreateCatalog(ctx, catalogParams(f.source, "one", "wh_one"))
		return err
	}, func() (err error) {
		engine, err = f.r.CreateEngine(ctx, followingEngineParams("after-catalog", engineConn, f.source))
		return err
	})
	f.want("engine against an open catalog", engine, map[string]string{"one": "wh_one"})

	engineConn = f.connection("sqe")
	race(func(tx *Repo) (err error) {
		engine, err = tx.CreateEngine(ctx, followingEngineParams("before-catalog", engineConn, f.source))
		return err
	}, func() error {
		_, err := f.r.CreateCatalog(ctx, catalogParams(f.source, "two", "wh_two"))
		return err
	})
	f.want("catalog against an open engine", engine, map[string]string{"one": "wh_one", "two": "wh_two"})

	catalogs, err := f.r.ListCatalogsByConnection(ctx, f.source)
	if err != nil {
		t.Fatal(err)
	}
	one, two := catalogs[0], catalogs[1]
	// The holder leaves while the other catalog of the warehouse arrives.
	race(func(tx *Repo) error {
		_, err := tx.CreateCatalog(ctx, catalogParams(f.source, "heir", "wh_one"))
		return err
	}, func() error {
		return f.r.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: one.ID, Enabled: false})
	})
	f.want("holder disabled against an open catalog", engine, map[string]string{"heir": "wh_one", two.Name: "wh_two"})
}

// TestFollowingEngine_WritesDoNotDeadlock: every catalog write of a followed
// connection takes its locks in the same order.
func TestFollowingEngine_WritesDoNotDeadlock(t *testing.T) {
	t.Parallel()
	f := newFollowFixture(t)
	engine := f.engine("sqe")
	want := map[string]string{}
	var catalogs []db.Catalog
	for i := range 4 {
		name := fmt.Sprintf("c%d", i)
		catalogs = append(catalogs, f.catalog(f.source, name, name))
		want[name] = name
	}
	var wg sync.WaitGroup
	for _, c := range catalogs {
		wg.Go(func() {
			for i := range 20 {
				if err := f.r.SetCatalogEnabled(context.Background(), db.SetCatalogEnabledParams{ID: c.ID, Enabled: i%2 == 1}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	f.want("after concurrent writes", engine, want)
}
