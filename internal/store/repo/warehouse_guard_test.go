package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"gorm.io/gorm"
)

// warehouseFixture is a followFixture that publishes policies.
type warehouseFixture struct {
	*followFixture
	published uuid.UUID
}

func newWarehouseFixture(t *testing.T) *warehouseFixture {
	t.Helper()
	return &warehouseFixture{followFixture: newFollowFixture(t)}
}

// newPolicyFixture is a warehouseFixture whose connections are not Polaris
// ones, so that only the rule of the published policies can refuse them.
func newPolicyFixture(t *testing.T) *warehouseFixture {
	t.Helper()
	f := newWarehouseFixture(t)
	f.source = f.connection("lakekeeper")
	return f
}

// at creates a connection of a kind at an address.
func (f *warehouseFixture) at(kind, url, config string) db.UUID {
	f.t.Helper()
	id := db.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := f.r.CreateCatalogConnection(context.Background(), db.CreateCatalogConnectionParams{
		ID: id, Name: kind + " " + UUIDString(id), Type: kind, Url: url, Config: []byte(config),
	}); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// publish publishes a revision that holds policies for exactly the catalogs.
func (f *warehouseFixture) publish(reason datapolicy.RevisionReason, catalogs ...db.Catalog) error {
	f.t.Helper()
	content := datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{}}
	for _, c := range catalogs {
		content.Catalogs[UUIDString(c.ID)] = datapolicy.CatalogContent{
			Tables: map[string]map[string]*datapolicy.TablePolicies{"sales": {"orders": {}}},
		}
	}
	raw, err := json.Marshal(content)
	if err != nil {
		f.t.Fatal(err)
	}
	rev, err := NewDataPolicies(f.gdb).PublishRevision(context.Background(),
		datapolicy.NewRevision(reason, raw, time.Now().Add(time.Hour), nil), f.published)
	if err == nil {
		f.published = rev.ID
	}
	return err
}

func (f *warehouseFixture) mustPublish(catalogs ...db.Catalog) {
	f.t.Helper()
	if err := f.publish(datapolicy.ReasonPublish, catalogs...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *warehouseFixture) move(c db.Catalog, warehouse string) error {
	f.t.Helper()
	_, err := f.r.UpdateCatalog(context.Background(), db.UpdateCatalogParams{
		ID: c.ID, Name: c.Name, Warehouse: &warehouse, Connector: c.Connector,
	})
	return err
}

func (f *warehouseFixture) readdress(conn db.UUID, url string) error {
	f.t.Helper()
	_, err := f.r.UpdateCatalogConnection(context.Background(), db.UpdateCatalogConnectionParams{ID: conn, Url: &url})
	return err
}

func (f *warehouseFixture) setEnabled(c db.Catalog, on bool) error {
	f.t.Helper()
	return f.r.SetCatalogEnabled(context.Background(), db.SetCatalogEnabledParams{ID: c.ID, Enabled: on})
}

// refused asserts that err refuses a second catalog and names the other one.
func (f *warehouseFixture) refused(step string, err error, other string) {
	f.t.Helper()
	var shared *datapolicy.SharedWarehouseError
	if !errors.As(err, &shared) || shared.Other != other {
		f.t.Errorf("%s = %v, want a refusal that names %q", step, err, other)
	}
}

func (f *warehouseFixture) allowed(step string, err error) {
	f.t.Helper()
	if err != nil {
		f.t.Errorf("%s = %v, want it allowed", step, err)
	}
}

// TestWarehouseGuard_SecondCatalog: no write puts a second catalog on the
// warehouse of a catalog with published policies.
func TestWarehouseGuard_SecondCatalog(t *testing.T) {
	t.Parallel()
	f := newPolicyFixture(t)
	ctx := context.Background()
	policied := f.catalog(f.source, "policied", "wh")
	same := f.at("lakekeeper", "HTTP://Lakekeeper.test/", `{}`)
	elsewhere := f.at("lakekeeper", "http://other.test", `{}`)
	otherKind := f.at("nessie", "http://lakekeeper.test", `{}`)
	free := f.catalog(f.source, "free", "wh2")
	f.catalog(elsewhere, "far", "wh")
	off := f.catalog(same, "off", "wh")
	f.enable(off, false)
	f.mustPublish(policied)

	create := func(conn db.UUID, name, warehouse string) error {
		_, err := f.r.CreateCatalog(ctx, catalogParams(conn, name, warehouse))
		return err
	}
	f.refused("create on the connection", create(f.source, "second", "WH"), "policied")
	f.refused("create on a connection at the same address", create(same, "second", "wh"), "policied")
	f.refused("move to the warehouse", f.move(free, "Wh"), "policied")
	f.refused("move the policied catalog to a taken warehouse", f.move(policied, "wh2"), "free")
	f.refused("move a connection to the address", f.readdress(elsewhere, "http://LAKEKEEPER.test"), "policied")
	f.refused("move the policied connection to a taken address", f.readdress(f.source, "http://other.test"), "far")
	f.refused("enable a catalog on the warehouse", f.setEnabled(off, true), "policied")

	if n, err := f.r.ListCatalogsByConnection(ctx, f.source); err != nil || len(n) != 2 {
		t.Errorf("the connection has %d catalogs, %v; want the 2 it had", len(n), err)
	}
	if got, err := f.r.GetCatalogByID(ctx, free.ID); err != nil || got.WarehouseName() != "wh2" {
		t.Errorf("the refused move left %q, %v", got.WarehouseName(), err)
	}
	if got, err := f.r.GetCatalogConnectionByID(ctx, elsewhere); err != nil || got.Url != "http://other.test" {
		t.Errorf("the refused address change left %q, %v", got.Url, err)
	}

	f.allowed("create on another warehouse", create(f.source, "third", "wh3"))
	f.allowed("create at another address", create(elsewhere, "fourth", "wh4"))
	f.allowed("create on another kind of connection", create(otherKind, "fifth", "wh"))
	f.allowed("edit the policied catalog in place", f.move(policied, "wh"))
	f.allowed("move the policied catalog to a free warehouse", f.move(policied, "wh5"))
	f.allowed("create on the warehouse it left", create(f.source, "sixth", "wh"))
}

// TestWarehouseGuard_DefaultWarehouse: a catalog without a warehouse is on its
// connection's own.
func TestWarehouseGuard_DefaultWarehouse(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	ctx := context.Background()
	conn := f.at("nessie", "http://nessie.test", `{"warehouse":"main"}`)
	policied := f.catalog(conn, "policied", "")
	other := f.at("nessie", "http://nessie.test", `{"warehouse":"dev"}`)
	f.catalog(other, "other", "")
	f.mustPublish(policied)

	_, err := f.r.CreateCatalog(ctx, catalogParams(conn, "second", "main"))
	f.refused("create on the connection's warehouse", err, "policied")
	_, err = f.r.UpdateCatalogConnection(ctx, db.UpdateCatalogConnectionParams{ID: other, Config: []byte(`{"warehouse":"main"}`)})
	f.refused("change a connection's warehouse", err, "policied")
}

// TestWarehouseGuard_AddressInConfig: a kind without a url has its address in
// the config, and connections to two servers are on two warehouses.
func TestWarehouseGuard_AddressInConfig(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ kind, config, elsewhere string }{
		{"hive", `{"metastore_uri":"thrift://a:9083"}`, `{"metastore_uri":"thrift://b:9083"}`},
		{"glue", `{"region":"us-east-1"}`, `{"region":"eu-west-1"}`},
		{"glue", `{"region":"us-east-1","catalog_id":"1"}`, `{"region":"us-east-1","catalog_id":"2"}`},
		{"sqlserver", `{"host":"a","port":"1433","database":"d"}`, `{"host":"b","port":"1433","database":"d"}`},
		{"mariadb", `{"host":"a","port":"3306","database":"d"}`, `{"host":"a","port":"3306","database":"e"}`},
		{"oracle", `{"host":"a","port":"1521","service_name":"s"}`, `{"host":"a","port":"1521","service_name":"t"}`},
		{"kafka", `{"nodes":"a:9092"}`, `{"nodes":"b:9092"}`},
	} {
		t.Run(c.kind+" "+c.elsewhere, func(t *testing.T) {
			t.Parallel()
			f := newWarehouseFixture(t)
			ctx := context.Background()
			policied := f.catalog(f.at(c.kind, "", c.config), "policied", "")
			f.mustPublish(policied)
			other := f.at(c.kind, "", c.elsewhere)
			_, err := f.r.CreateCatalog(ctx, catalogParams(other, "other", ""))
			f.allowed("create on another server", err)
			_, err = f.r.CreateCatalog(ctx, catalogParams(f.at(c.kind, "", c.config), "second", ""))
			f.refused("create on the same server", err, "policied")
			_, err = f.r.UpdateCatalogConnection(ctx, db.UpdateCatalogConnectionParams{ID: other, Config: []byte(c.config)})
			f.refused("move a connection to the server", err, "policied")
		})
	}
}

// TestWarehouseGuard_FirstPublish: a catalog gets its first policy only while
// it is alone on its warehouse.
func TestWarehouseGuard_FirstPublish(t *testing.T) {
	t.Parallel()
	for _, reason := range []datapolicy.RevisionReason{datapolicy.ReasonPublish, datapolicy.ReasonRollback} {
		t.Run(string(reason), func(t *testing.T) {
			t.Parallel()
			f := newPolicyFixture(t)
			a := f.catalog(f.source, "a", "wh")
			b := f.catalog(f.at("lakekeeper", "http://lakekeeper.test", `{}`), "b", "WH")
			wantRefused := func(step string) {
				t.Helper()
				var refused *datapolicy.RefusedError
				err := f.publish(reason, a)
				if !errors.As(err, &refused) || len(refused.Problems) != 1 ||
					refused.Problems[0].Code != datapolicy.ProblemWarehouseShared || refused.Problems[0].Detail != "b" {
					t.Errorf("%s = %v, want a refusal that names b", step, err)
				}
			}
			wantRefused("the first revision")
			f.mustPublish()
			wantRefused("a later revision")

			// Removing the other catalog, which disables it, settles the pair.
			f.enable(b, false)
			f.allowed("publish alone", f.publish(reason, a))
		})
	}
}

// TestWarehouseGuard_ExistingPair: a pair that already has policies keeps
// working. Neither its policies nor an edit that leaves it as it is are refused.
func TestWarehouseGuard_ExistingPair(t *testing.T) {
	t.Parallel()
	f := newPolicyFixture(t)
	policied := f.catalog(f.source, "policied", "wh")
	f.mustPublish(policied)
	// As a release without the guard left it.
	conn := f.at("lakekeeper", "http://elsewhere.test", `{}`)
	second := f.catalog(conn, "second", "wh")
	if err := f.gdb.Table("catalog_connections").Where("id = ?", UUIDString(conn)).
		Update("url", "http://lakekeeper.test").Error; err != nil {
		t.Fatal(err)
	}

	for _, reason := range []datapolicy.RevisionReason{datapolicy.ReasonPublish, datapolicy.ReasonRollback, datapolicy.ReasonReissue} {
		f.allowed(string(reason), f.publish(reason, policied))
	}
	f.allowed("edit the policied catalog", f.move(policied, "wh"))
	f.allowed("edit the second catalog", f.move(second, "wh"))
	f.allowed("save the connection again", f.readdress(conn, "http://lakekeeper.test/"))
	var refused *datapolicy.RefusedError
	if err := f.publish(datapolicy.ReasonPublish, policied, second); !errors.As(err, &refused) {
		t.Errorf("the first policy of the second catalog = %v, want a refusal", err)
	}
	f.allowed("move the second catalog away", f.move(second, "wh2"))
	f.refused("move it back", f.move(second, "wh"), "policied")
}

// TestWarehouseGuard_EnableBesideDisable: enabling a catalog of a pair, while
// a disable of it is about to commit, is refused: the disable ends the pair.
func TestWarehouseGuard_EnableBesideDisable(t *testing.T) {
	t.Parallel()
	f := newPolicyFixture(t)
	ctx := context.Background()
	f.mustPublish(f.catalog(f.source, "policied", "wh"))
	// A pair as a release without the guard left it.
	second := f.catalog(f.source, "second", "wh2")
	if err := f.gdb.Table("catalogs").Where("id = ?", UUIDString(second.ID)).Update("warehouse", "wh").Error; err != nil {
		t.Fatal(err)
	}

	held, commit, disabled := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		disabled <- f.r.TxCatalogWrite(ctx, func(tx *Repo) error {
			err := tx.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: second.ID})
			close(held)
			<-commit
			return err
		})
	}()
	<-held
	// The enable waits for the connection, which the disable holds. Every plain
	// read it did before asking for it is older than the disable's commit.
	waiting := make(chan struct{})
	var once sync.Once
	if err := f.gdb.Callback().Query().Before("gorm:query").Register("enable_waits", func(tx *gorm.DB) {
		if tx.Statement.Table == "catalog_connections" {
			once.Do(func() { close(waiting) })
		}
	}); err != nil {
		t.Fatal(err)
	}
	enabled := make(chan error, 1)
	go func() {
		enabled <- f.r.SetCatalogEnabled(ctx, db.SetCatalogEnabledParams{ID: second.ID, Enabled: true})
	}()
	<-waiting
	close(commit)
	f.allowed("disable", <-disabled)
	f.refused("enable beside the disable", <-enabled, "policied")
}

// TestWarehouseGuard_NoPolicies: without published policies a warehouse may
// have any number of catalogs.
func TestWarehouseGuard_NoPolicies(t *testing.T) {
	t.Parallel()
	f := newPolicyFixture(t)
	f.catalog(f.source, "a", "wh")
	b := f.catalog(f.source, "b", "wh")
	f.mustPublish()
	c := f.catalog(f.source, "c", "wh2")
	f.allowed("move", f.move(c, "wh"))
	f.allowed("disable", f.setEnabled(b, false))
	f.allowed("enable", f.setEnabled(b, true))
	f.allowed("readdress", f.readdress(f.source, "http://other.test"))
}

// wantWithheld asserts which of the catalogs a following engine must not reach.
func (f *warehouseFixture) wantWithheld(step string, want []db.Catalog, catalogs ...db.Catalog) {
	f.t.Helper()
	withheld := NewDataPolicies(f.gdb).PolicyWithheld(context.Background())
	for _, c := range catalogs {
		expected := slices.ContainsFunc(want, func(w db.Catalog) bool { return w.ID == c.ID })
		if got := withheld(uuid.UUID(c.ID.Bytes)); got != expected {
			f.t.Errorf("%s: %s withheld = %v, want %v", step, c.Name, got, expected)
		}
	}
}

// wantShared asserts the pairs there are when the catalogs of policied are the
// ones with data policies, each written "catalog<other".
func (f *warehouseFixture) wantShared(step string, policied []db.Catalog, want ...string) {
	f.t.Helper()
	set := map[uuid.UUID]bool{}
	for _, c := range policied {
		set[uuid.UUID(c.ID.Bytes)] = true
	}
	shared, err := NewDataPolicies(f.gdb).SharedWarehouses(context.Background(), set)
	if err != nil {
		f.t.Fatalf("%s: %v", step, err)
	}
	var got []string
	for _, s := range shared {
		got = append(got, s.Catalog+"<"+s.Other)
	}
	if !slices.Equal(got, want) {
		f.t.Errorf("%s: shared warehouses = %v, want %v", step, got, want)
	}
}

// TestWarehouseGuard_SharedPair: in a pair from before the guard, the catalog
// without policies is withheld too, and the policied one can still be
// tightened and rolled back.
func TestWarehouseGuard_SharedPair(t *testing.T) {
	t.Parallel()
	f := newPolicyFixture(t)
	policied := f.catalog(f.source, "policied", "wh")
	unrelated := f.catalog(f.source, "unrelated", "wh2")
	f.mustPublish(policied)
	f.wantWithheld("alone", []db.Catalog{policied}, policied, unrelated)

	other := f.duplicate(f.source, "other", "WH")
	off := f.duplicate(f.source, "off", "wh")
	f.enable(off, false)
	all := []db.Catalog{policied, other, off, unrelated}
	f.wantWithheld("pair", []db.Catalog{policied, other}, all...)
	f.wantShared("pair", []db.Catalog{policied}, "policied<other")

	f.allowed("tighten", f.publish(datapolicy.ReasonPublish, policied))
	f.allowed("roll back", f.publish(datapolicy.ReasonRollback, policied))

	f.enable(policied, false)
	f.wantWithheld("removed policied catalog", []db.Catalog{policied, other}, all...)
	f.enable(other, false)
	f.wantWithheld("settled", []db.Catalog{policied}, all...)
	f.wantShared("settled", []db.Catalog{policied})
	f.allowed("enable alone", f.setEnabled(policied, true))

	// Back into a pair, then unpublish.
	if err := f.gdb.Table("catalogs").Where("id = ?", UUIDString(other.ID)).Update("enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	f.wantWithheld("pair again", []db.Catalog{policied, other}, all...)
	f.mustPublish()
	f.wantWithheld("unpublished", nil, all...)
	// The policies would now be the first ones of a catalog in a pair.
	var refused *datapolicy.RefusedError
	if err := f.publish(datapolicy.ReasonRollback, policied); !errors.As(err, &refused) {
		t.Errorf("roll back to removed policies = %v, want a refusal", err)
	}
}

// TestWarehouseGuard_BothPolicied: a pair of two catalogs with policies is one
// each way, and it takes no other catalog to make either one withheld.
func TestWarehouseGuard_BothPolicied(t *testing.T) {
	t.Parallel()
	f := newPolicyFixture(t)
	b := f.catalog(f.source, "b", "wh")
	a := f.catalog(f.source, "a", "wh2")
	f.mustPublish(a, b)
	if err := f.gdb.Table("catalogs").Where("id = ?", UUIDString(a.ID)).Update("warehouse", "wh").Error; err != nil {
		t.Fatal(err)
	}
	f.wantShared("both published", []db.Catalog{a, b}, "a<b", "b<a")
	f.wantWithheld("both published", []db.Catalog{a, b}, a, b)
	f.wantShared("one removed from the publish", []db.Catalog{b}, "b<a")
	f.wantShared("none", nil)
}

// TestWarehouseGuard_WithheldReads: catalogs and connections are read only when
// some catalog has published policies, and every catalog is withheld when they
// cannot be.
func TestWarehouseGuard_WithheldReads(t *testing.T) {
	t.Parallel()
	f := newPolicyFixture(t)
	policied := f.catalog(f.source, "policied", "wh")
	f.mustPublish()
	var read atomic.Int32
	if err := f.gdb.Callback().Query().Before("gorm:query").Register("count_reads", func(tx *gorm.DB) {
		if tx.Statement.Table == "catalogs" || tx.Statement.Table == "catalog_connections" {
			read.Add(1)
		}
	}); err != nil {
		t.Fatal(err)
	}
	f.wantWithheld("nothing published", nil, policied)
	if n := read.Load(); n != 0 {
		t.Errorf("nothing published: %d reads of catalogs and connections", n)
	}

	f.mustPublish(policied)
	if err := f.gdb.Table("catalog_connections").Where("id = ?", UUIDString(f.source)).
		Update("config", "[]").Error; err != nil {
		t.Fatal(err)
	}
	if !NewDataPolicies(f.gdb).PolicyWithheld(context.Background())(uuid.New()) {
		t.Error("unreadable catalogs withhold every catalog")
	}
}

// TestWarehouseGuard_Race: of a catalog's first publish and the registration
// of a second one on its warehouse, on a connection of its own, one is refused.
func TestWarehouseGuard_Race(t *testing.T) {
	t.Parallel()
	f := newPolicyFixture(t)
	f.mustPublish()
	var policied []db.Catalog
	for i := range 10 {
		name := fmt.Sprintf("wh%d", i)
		first := f.catalog(f.source, name, name)
		created := make(chan error, 1)
		go func() {
			ctx := context.Background()
			created <- f.r.TxCatalogWrite(ctx, func(tx *Repo) error {
				if err := tx.LockPublishedPolicies(ctx); err != nil {
					return err
				}
				conn, err := tx.CreateCatalogConnection(ctx, db.CreateCatalogConnectionParams{
					ID: db.UUID{Bytes: uuid.New(), Valid: true}, Name: "second " + name, Type: "lakekeeper", Url: "http://lakekeeper.test", Config: []byte(`{}`),
				})
				if err != nil {
					return err
				}
				_, err = tx.CreateCatalog(ctx, catalogParams(conn.ID, "second "+name, name))
				return err
			})
		}()
		publishErr := f.publish(datapolicy.ReasonPublish, append(slices.Clone(policied), first)...)
		createErr := <-created
		var refused *datapolicy.RefusedError
		var shared *datapolicy.SharedWarehouseError
		switch {
		case publishErr == nil && errors.As(createErr, &shared):
			policied = append(policied, first)
		case createErr == nil && errors.As(publishErr, &refused):
		default:
			t.Fatalf("round %d: publish = %v, create = %v; want exactly one refused", i, publishErr, createErr)
		}
	}
}

// registered asserts that err refuses a second registration of a Polaris
// catalog and names the first one.
func (f *warehouseFixture) registered(step string, err error, existing string) {
	f.t.Helper()
	var again *catalogs.AlreadyRegisteredError
	if !errors.As(err, &again) || again.Existing != existing {
		f.t.Errorf("%s = %v, want it refused as registered by %q", step, err, existing)
	}
}

func (f *warehouseFixture) create(conn db.UUID, name, warehouse string) error {
	f.t.Helper()
	_, err := f.r.CreateCatalog(context.Background(), catalogParams(conn, name, warehouse))
	return err
}

func (f *warehouseFixture) reconfigure(conn db.UUID, config string) error {
	f.t.Helper()
	_, err := f.r.UpdateCatalogConnection(context.Background(), db.UpdateCatalogConnectionParams{ID: conn, Config: []byte(config)})
	return err
}

// duplicate creates a catalog and then puts it on a warehouse another one has,
// as a release without the guard left it.
func (f *warehouseFixture) duplicate(conn db.UUID, name, warehouse string) db.Catalog {
	f.t.Helper()
	c := f.catalog(conn, name, "free-"+name)
	if err := f.gdb.Table("catalogs").Where("id = ?", UUIDString(c.ID)).
		Updates(map[string]any{"warehouse": warehouse, "source_ref": warehouse}).Error; err != nil {
		f.t.Fatal(err)
	}
	c.Warehouse = &warehouse
	return c
}

// TestWarehouseGuard_PolarisOnce: no write registers a Polaris catalog a second
// time, whether or not data policies were ever published.
func TestWarehouseGuard_PolarisOnce(t *testing.T) {
	t.Parallel()
	for _, published := range []bool{false, true} {
		t.Run(fmt.Sprintf("published=%t", published), func(t *testing.T) {
			t.Parallel()
			f := newWarehouseFixture(t)
			if published {
				f.mustPublish()
			}
			f.catalog(f.source, "first", "wh")
			same := f.at("polaris", "HTTP://Polaris.test/", `{}`)
			elsewhere := f.at("polaris", "http://other.test", `{}`)
			free := f.catalog(f.source, "free", "wh2")
			f.catalog(elsewhere, "far", "wh")
			off := f.catalog(same, "off", "wh3")
			f.enable(off, false)

			f.registered("create on the connection", f.create(f.source, "second", "WH"), "first")
			f.registered("create on a connection at the same address", f.create(same, "second", "wh"), "first")
			f.registered("move to the warehouse", f.move(free, "Wh"), "first")
			f.registered("move a connection to the address", f.readdress(elsewhere, "http://POLARIS.test"), "first")
			f.allowed("move a removed catalog to the warehouse", f.move(off, "wh"))
			f.registered("enable a catalog on the warehouse", f.setEnabled(off, true), "first")

			if rows, err := f.r.ListCatalogsByConnection(context.Background(), f.source); err != nil || len(rows) != 2 {
				t.Errorf("the connection has %d catalogs, %v; want the 2 it had", len(rows), err)
			}
			f.allowed("create on another warehouse", f.create(f.source, "third", "wh4"))
			f.allowed("create at another address", f.create(elsewhere, "fourth", "wh4"))
			f.allowed("edit a catalog in place", f.move(free, "wh2"))
		})
	}
}

// TestWarehouseGuard_BothRules: a write that breaks both rules is refused as a
// second registration.
func TestWarehouseGuard_BothRules(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	f.mustPublish(f.catalog(f.source, "policied", "wh"))
	f.registered("create", f.create(f.source, "second", "wh"), "policied")
}

// TestWarehouseGuard_PolarisDefaultWarehouse: a catalog without a warehouse is
// registered on its connection's own.
func TestWarehouseGuard_PolarisDefaultWarehouse(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	conn := f.at("polaris", "http://default.test", `{"warehouse":"main"}`)
	f.catalog(conn, "first", "")
	other := f.at("polaris", "http://default.test", `{"warehouse":"dev"}`)
	f.catalog(other, "other", "")

	f.registered("create on the connection's warehouse", f.create(conn, "second", "main"), "first")
	f.registered("change a connection's warehouse", f.reconfigure(other, `{"warehouse":"main"}`), "first")
}

// TestWarehouseGuard_PolarisRealm: two realms of one server hold two catalogs,
// and a connection without a realm is in the default one.
func TestWarehouseGuard_PolarisRealm(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	f.catalog(f.source, "first", "wh")
	tenant := f.at("polaris", "http://polaris.test", `{"realm":"tenant"}`)
	f.allowed("create in another realm", f.create(tenant, "second", "wh"))
	upper := f.at("polaris", "http://polaris.test", `{"realm":"TENANT"}`)
	f.allowed("create in a realm of another letter case", f.create(upper, "third", "wh"))
	named := f.at("polaris", "http://polaris.test", `{"realm":"POLARIS"}`)
	f.registered("create in the default realm, by name", f.create(named, "fourth", "wh"), "first")

	f.registered("move a connection to a taken realm", f.reconfigure(tenant, `{"realm":"TENANT"}`), "third")
	f.registered("move a connection to the default realm", f.reconfigure(tenant, `{}`), "first")
	f.allowed("move a connection to a free realm", f.reconfigure(tenant, `{"realm":"free"}`))
}

// TestWarehouseGuard_PolicyIgnoresRealm: a catalog with published policies
// stays alone on its warehouse across realms (ADR 0033).
func TestWarehouseGuard_PolicyIgnoresRealm(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	f.mustPublish(f.catalog(f.source, "policied", "wh"))
	tenant := f.at("polaris", "http://polaris.test", `{"realm":"tenant"}`)
	f.refused("create in another realm", f.create(tenant, "second", "wh"), "policied")
}

// TestWarehouseGuard_PolarisDuplicates: two registrations from before the
// guard keep working, and can be edited and removed.
func TestWarehouseGuard_PolarisDuplicates(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	ctx := context.Background()
	first := f.catalog(f.source, "first", "wh")
	second := f.duplicate(f.source, "second", "wh")
	conn := f.at("polaris", "http://polaris.test", `{}`)
	third := f.duplicate(conn, "third", "wh")

	description := "edited"
	_, err := f.r.UpdateCatalog(ctx, db.UpdateCatalogParams{
		ID: second.ID, Name: "renamed", Description: &description, Warehouse: second.Warehouse,
		Connector: second.Connector, ExtraProps: []byte(`{"a":"b"}`),
	})
	f.allowed("rename and edit", err)
	name, creds := "renamed connection", "sealed"
	_, err = f.r.UpdateCatalogConnection(ctx, db.UpdateCatalogConnectionParams{
		ID: conn, Name: &name, CredentialsEnc: &creds, Config: []byte(`{}`),
	})
	f.allowed("change the connection's name and credentials", err)
	f.allowed("save the address again", f.readdress(conn, "http://polaris.test/"))
	f.allowed("disable", f.setEnabled(second, false))
	f.registered("enable beside the others", f.setEnabled(second, true), "first")
	f.allowed("move a duplicate away", f.move(third, "wh2"))
	f.registered("move it back", f.move(third, "wh"), "first")
	f.allowed("delete", f.r.DeleteCatalog(ctx, first.ID))
	f.allowed("enable the only one left", f.setEnabled(second, true))
}

// TestWarehouseGuard_PolarisRemoved: a removed catalog can be registered again,
// unless its policies are still published.
func TestWarehouseGuard_PolarisRemoved(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	f.mustPublish()
	removed := f.catalog(f.source, "removed", "wh")
	policied := f.catalog(f.source, "policied", "wh2")
	f.mustPublish(policied)
	f.enable(removed, false)
	f.enable(policied, false)

	f.allowed("register the removed catalog again", f.create(f.source, "again", "wh"))
	f.refused("register the policied one again", f.create(f.source, "once more", "wh2"), "policied")
}

// TestWarehouseGuard_OtherKinds: another kind of connection may register
// several catalogs on one warehouse.
func TestWarehouseGuard_OtherKinds(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	f.mustPublish()
	for _, kind := range []string{"lakekeeper", "hive"} {
		conn := f.at(kind, "http://"+kind+".test", `{}`)
		f.catalog(conn, kind+" one", "wh")
		f.allowed("a second catalog on "+kind, f.create(conn, kind+" two", "wh"))
	}
}

// TestWarehouseGuard_FirstPublishOfDuplicate: a duplicate from before the
// guard does not make the pair an old one for the policy rule.
func TestWarehouseGuard_FirstPublishOfDuplicate(t *testing.T) {
	t.Parallel()
	for _, published := range []bool{false, true} {
		t.Run(fmt.Sprintf("published=%t", published), func(t *testing.T) {
			t.Parallel()
			f := newWarehouseFixture(t)
			if published {
				f.mustPublish()
			}
			a := f.catalog(f.source, "a", "wh")
			f.duplicate(f.source, "b", "wh")
			var refused *datapolicy.RefusedError
			err := f.publish(datapolicy.ReasonPublish, a)
			if !errors.As(err, &refused) || len(refused.Problems) != 1 || refused.Problems[0].Detail != "b" {
				t.Errorf("publish = %v, want one refusal that names b", err)
			}
		})
	}
}

// TestWarehouseGuard_PolarisRace: of two concurrent registrations of a Polaris
// catalog, on two connections and with nothing ever published, one is refused.
func TestWarehouseGuard_PolarisRace(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	ctx := context.Background()
	other := f.at("polaris", "http://polaris.test", `{}`)
	for i := range 10 {
		name := fmt.Sprintf("wh%d", i)
		start := make(chan struct{})
		results := make(chan error, 2)
		for j, conn := range []db.UUID{f.source, other} {
			go func() {
				<-start
				_, err := f.r.CreateCatalog(ctx, catalogParams(conn, fmt.Sprintf("%s-%d", name, j), name))
				results <- err
			}()
		}
		close(start)
		a, b := <-results, <-results
		if a != nil {
			a, b = b, a
		}
		var again *catalogs.AlreadyRegisteredError
		if a != nil || !errors.As(b, &again) {
			t.Fatalf("round %d: %v and %v; want exactly one refused", i, a, b)
		}
	}
}

// TestWarehouseGuard_WritesDoNotDeadlock: catalog writes, connection writes, an
// engine that follows the connection and publications, the first one included,
// take their locks in one order.
func TestWarehouseGuard_WritesDoNotDeadlock(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
	ctx := context.Background()
	var catalogs []db.Catalog
	for i := range 3 {
		name := fmt.Sprintf("c%d", i)
		catalogs = append(catalogs, f.catalog(f.source, name, name))
	}
	other := f.at("polaris", "http://other.test", `{}`)

	for round := range 5 {
		var wg sync.WaitGroup
		run := func(step string, write func() error) {
			wg.Go(func() {
				if err := write(); err != nil {
					t.Errorf("round %d: %s: %v", round, step, err)
				}
			})
		}
		name := fmt.Sprintf("r%d", round)
		run("publish", func() error { return f.publish(datapolicy.ReasonPublish, catalogs[0]) })
		run("create on the followed connection", func() error { return f.create(f.source, name, name) })
		run("create on another connection", func() error { return f.create(other, "other "+name, "other-"+name) })
		run("edit", func() error { return f.move(catalogs[1], catalogs[1].WarehouseName()) })
		run("disable and enable", func() error {
			if err := f.setEnabled(catalogs[2], false); err != nil {
				return err
			}
			return f.setEnabled(catalogs[2], true)
		})
		run("save the address", func() error { return f.readdress(f.source, "http://polaris.test/") })
		engineConn := f.connection("sqe")
		run("register an engine", func() error {
			_, err := f.r.CreateEngine(ctx, followingEngineParams("sqe "+name, engineConn, f.source))
			return err
		})
		wg.Wait()
	}
}
