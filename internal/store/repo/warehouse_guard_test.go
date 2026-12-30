package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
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
	f := newWarehouseFixture(t)
	ctx := context.Background()
	policied := f.catalog(f.source, "policied", "wh")
	same := f.at("polaris", "HTTP://Polaris.test/", `{}`)
	elsewhere := f.at("polaris", "http://other.test", `{}`)
	otherKind := f.at("lakekeeper", "http://polaris.test", `{}`)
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
	f.refused("move a connection to the address", f.readdress(elsewhere, "http://POLARIS.test"), "policied")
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
			f := newWarehouseFixture(t)
			a := f.catalog(f.source, "a", "wh")
			b := f.catalog(f.at("polaris", "http://polaris.test", `{}`), "b", "WH")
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
	f := newWarehouseFixture(t)
	policied := f.catalog(f.source, "policied", "wh")
	f.mustPublish(policied)
	// As a release without the guard left it.
	conn := f.at("polaris", "http://elsewhere.test", `{}`)
	second := f.catalog(conn, "second", "wh")
	if err := f.gdb.Table("catalog_connections").Where("id = ?", UUIDString(conn)).
		Update("url", "http://polaris.test").Error; err != nil {
		t.Fatal(err)
	}

	for _, reason := range []datapolicy.RevisionReason{datapolicy.ReasonPublish, datapolicy.ReasonRollback, datapolicy.ReasonReissue} {
		f.allowed(string(reason), f.publish(reason, policied))
	}
	f.allowed("edit the policied catalog", f.move(policied, "wh"))
	f.allowed("edit the second catalog", f.move(second, "wh"))
	f.allowed("save the connection again", f.readdress(conn, "http://polaris.test/"))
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
	f := newWarehouseFixture(t)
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
	f := newWarehouseFixture(t)
	f.catalog(f.source, "a", "wh")
	b := f.catalog(f.source, "b", "wh")
	f.mustPublish()
	c := f.catalog(f.source, "c", "wh2")
	f.allowed("move", f.move(c, "wh"))
	f.allowed("disable", f.setEnabled(b, false))
	f.allowed("enable", f.setEnabled(b, true))
	f.allowed("readdress", f.readdress(f.source, "http://other.test"))
}

// TestWarehouseGuard_Race: of a catalog's first publish and the registration
// of a second one on its warehouse, on a connection of its own, one is refused.
func TestWarehouseGuard_Race(t *testing.T) {
	t.Parallel()
	f := newWarehouseFixture(t)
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
					ID: db.UUID{Bytes: uuid.New(), Valid: true}, Name: "second " + name, Type: "polaris", Url: "http://polaris.test", Config: []byte(`{}`),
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
