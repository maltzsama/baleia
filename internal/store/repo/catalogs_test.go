package repo

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestCatalogConfig: a catalog's own configuration (#1064) is stored on create,
// kept by an update that does not carry one, and replaced by one that does.
func TestCatalogConfig(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	r := New(gdb)

	cluster := model.TrinoCluster{
		ID: model.UUID(NewUUID()), Name: model.Text("catalog-config-cluster"),
		CoordinatorURL: "http://trino.test", CreatedAt: time.Now().UTC(),
	}
	if err := gdb.Create(&cluster).Error; err != nil {
		t.Fatalf("create cluster: %v", err)
	}
	connID := db.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := r.CreateCatalogConnection(ctx, db.CreateCatalogConnectionParams{
		ID: connID, Name: "events", Type: "polaris", Url: "http://polaris.test", Config: []byte(`{}`),
	}); err != nil {
		t.Fatalf("CreateCatalogConnection: %v", err)
	}

	config := func(c db.Catalog) map[string]string {
		t.Helper()
		values, err := c.ConfigValues()
		if err != nil {
			t.Fatalf("ConfigValues: %v", err)
		}
		return values
	}
	reread := func(id db.UUID) db.Catalog {
		t.Helper()
		c, err := r.GetCatalogByID(ctx, id)
		if err != nil {
			t.Fatalf("GetCatalogByID: %v", err)
		}
		return c
	}

	plain, err := r.CreateCatalog(ctx, db.CreateCatalogParams{
		ConnectionID: connID, Name: "plain", TrinoCatalogName: strPtr("plain"), ClusterID: PGUUID(string(cluster.ID)),
		Warehouse: strPtr("wh"), Connector: strPtr("iceberg"), ExtraProps: []byte(`{}`),
	})
	if err != nil {
		t.Fatalf("CreateCatalog without config: %v", err)
	}
	if got := config(reread(plain.ID)); len(got) != 0 {
		t.Errorf("a catalog created without config = %v, want empty", got)
	}

	topics := map[string]string{"topics": "orders,payments", "schema": "default"}
	created, err := r.CreateCatalog(ctx, db.CreateCatalogParams{
		ConnectionID: connID, Name: "stream", TrinoCatalogName: strPtr("stream"), ClusterID: PGUUID(string(cluster.ID)),
		Warehouse: strPtr(""), Connector: strPtr("kafka"), ExtraProps: []byte(`{}`),
		Config: []byte(`{"topics":"orders,payments","schema":"default"}`),
	})
	if err != nil {
		t.Fatalf("CreateCatalog: %v", err)
	}
	if got := config(reread(created.ID)); !maps.Equal(got, topics) {
		t.Errorf("stored config = %v, want %v", got, topics)
	}

	update := func(cfg []byte) db.Catalog {
		t.Helper()
		c := reread(created.ID)
		updated, err := r.UpdateCatalog(ctx, db.UpdateCatalogParams{
			ID: c.ID, Name: c.Name, Description: c.Description, Warehouse: c.Warehouse,
			Connector: c.Connector, ExtraProps: c.ExtraProps, TrinoCatalogName: c.TrinoCatalogName, Config: cfg,
		})
		if err != nil {
			t.Fatalf("UpdateCatalog: %v", err)
		}
		return updated
	}
	if got := config(update(nil)); !maps.Equal(got, topics) {
		t.Errorf("after an update without config = %v, want it kept: %v", got, topics)
	}
	replaced := map[string]string{"topics": "payments", "schema": "events"}
	if got := config(update([]byte(`{"topics":"payments","schema":"events"}`))); !maps.Equal(got, replaced) {
		t.Errorf("after an update with config = %v, want %v", got, replaced)
	}
}

// TestEngineUse: anything a delete would cascade to, or be refused by, keeps
// the engine; Baleia's own background rows do not (#1425).
func TestEngineUse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gdb := openTestGorm(t)
	r := New(gdb)

	def, err := r.GetDefaultTrinoEngine(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := r.GetDefaultTrinoCluster(ctx)
	if err != nil {
		t.Fatal(err)
	}
	engineID := model.UUID(UUIDString(def.Engine.ID))
	clusterID := model.UUID(UUIDString(cluster.ID))
	connID := model.UUID(UUIDString(def.CatalogConnection.ID))

	password := "x"
	user := model.User{ID: model.UUID(NewUUID()), Name: "u", Email: "u@use.test", Role: "admin", PasswordHash: &password}
	workspace := model.Workspace{ID: model.UUID(NewUUID()), Name: "w", Type: "personal", PolarisCatalogName: "w", OwnerUserID: &user.ID}
	other := model.CatalogConnection{ID: model.UUID(NewUUID()), Name: "other", Type: "polaris", URL: "http://p.test"}
	for _, row := range []any{&user, &workspace, &other} {
		if err := gdb.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	catalog := func(conn model.UUID, clusterRef *model.UUID) *model.Catalog {
		name := model.Text("c_" + NewUUID()[:8])
		warehouse, connector := "wh", model.Text("iceberg")
		c := &model.Catalog{ID: model.UUID(NewUUID()), ConnectionID: conn, Name: name, Origin: "native"}
		if clusterRef != nil {
			c.Origin, c.TrinoCatalogName, c.ClusterID, c.Warehouse, c.Connector = "source", &name, clusterRef, &warehouse, &connector
		}
		return c
	}
	bound := catalog(other.ID, nil)
	if err := gdb.Create(bound).Error; err != nil {
		t.Fatal(err)
	}

	use := func() string {
		t.Helper()
		got, err := r.EngineUse(ctx, def.Engine.ID, cluster.ID, def.CatalogConnection.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	now := time.Now().UTC().Truncate(time.Millisecond) // MySQL keeps milliseconds, and deletes match on it
	for _, row := range []any{
		&model.ClusterSnapshot{ID: model.UUID(NewUUID()), EngineID: engineID, CapturedAt: now},
		&model.EngineCatalogObservation{EngineID: engineID, CatalogName: "seen", Mode: "adopted", Present: true},
		&model.CatalogReconcileRun{ID: model.UUID(NewUUID()), EngineID: engineID, StartedAt: now, FinishedAt: now},
		&model.TrinoCatalogRegistry{ClusterID: clusterID, CatalogName: "gone", ConnectorName: "iceberg", Properties: model.JSON("{}"), Enabled: true},
	} {
		if err := gdb.Create(row).Error; err != nil {
			t.Fatalf("%T: %v", row, err)
		}
	}
	// A dropped catalog leaves its registry row disabled.
	if err := r.SoftDeleteTrinoCatalogRegistry(ctx, db.SoftDeleteTrinoCatalogRegistryParams{ClusterID: cluster.ID, CatalogName: "gone"}); err != nil {
		t.Fatal(err)
	}
	if got := use(); got != "" {
		t.Fatalf("background rows: use = %q, want none", got)
	}

	for _, tt := range []struct {
		want string
		row  any
	}{
		{"catalog bindings", &model.CatalogBinding{ID: model.UUID(NewUUID()), CatalogID: bound.ID, EngineID: engineID, EngineCatalogName: "b", Mode: "native"}},
		{"catalogs", catalog(other.ID, &clusterID)},
		{"catalogs", catalog(connID, nil)},
		{"registry catalogs", &model.TrinoCatalogRegistry{ClusterID: clusterID, CatalogName: "live", ConnectorName: "iceberg", Properties: model.JSON("{}"), Enabled: true}},
		{"BI keys", &model.APIKey{ID: model.UUID(NewUUID()), UserID: user.ID, Kind: "bi", WorkspaceID: &workspace.ID, EngineID: &engineID, Name: "k", KeyHash: "h"}},
		{"query history", &model.QueryExecution{ID: model.UUID(NewUUID()), WorkspaceID: workspace.ID, UserID: user.ID, Status: "finished", SQL: "SELECT 1", StartedAt: now, EngineID: &engineID}},
		{"query snapshots", &model.TrinoQuerySnapshot{ID: model.UUID(NewUUID()), TrinoQueryID: "q", EngineID: engineID, Origin: "trino_direct", User: "u", State: "finished", SQL: "SELECT 1", CreatedAt: now}},
		{"queue capacities", &model.EngineQueueCapacity{EngineID: engineID, Class: "interactive", MaxRunning: 1, MaxQueued: 1, QueueTimeoutMs: 1000}},
		{"data policy state", &model.DataPolicyEngineStatus{EngineID: engineID, ReportedAt: now}},
		{"resource group revisions", &model.TrinoResourceGroupRevision{ID: model.UUID(NewUUID()), EngineID: engineID, Revision: 1, Config: model.JSON("{}")}},
		{"migrations", &model.Migration{ID: model.UUID(NewUUID()), CreatedBy: user.ID, Name: "m", SourceType: "nessie", SourceURL: "http://n.test", TargetCatalogConnectionID: connID}},
	} {
		if err := gdb.Create(tt.row).Error; err != nil {
			t.Fatalf("%s: create %T: %v", tt.want, tt.row, err)
		}
		if got := use(); got != tt.want {
			t.Errorf("use = %q, want %q", got, tt.want)
		}
		if err := gdb.Delete(tt.row).Error; err != nil {
			t.Fatalf("%s: delete %T: %v", tt.want, tt.row, err)
		}
		if got := use(); got != "" {
			t.Fatalf("after deleting %T: use = %q", tt.row, got)
		}
	}

	if _, err := r.SetEngineMaxRunningTotal(ctx, db.SetEngineMaxRunningTotalParams{ID: def.Engine.ID, MaxRunningTotal: new(int32(2))}); err != nil {
		t.Fatal(err)
	}
	if got := use(); got != "a running ceiling" {
		t.Errorf("use = %q, want a running ceiling", got)
	}
}

// TestCatalogOfConnectionAlone: in a store with no Trino engine, Iceberg catalogs are
// stored and granted with neither a Trino name nor a cluster (#1438). It runs on
// every engine the test database can be.
func TestCatalogOfConnectionAlone(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	r := New(gdb)
	// The store is seeded with a default Trino cluster and engine.
	for _, seeded := range []any{&model.TrinoCluster{}, &model.Engine{}} {
		if err := gdb.Where("1 = 1").Delete(seeded).Error; err != nil {
			t.Fatalf("delete %T: %v", seeded, err)
		}
	}
	password := "x"
	owner, err := r.CreateUser(ctx, db.CreateUserParams{Name: "a", Email: "a@lake.test", PasswordHash: &password, Role: "admin", AuthProvider: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := r.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "lake", Type: "personal", OwnerUserID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	connID := db.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := r.CreateCatalogConnection(ctx, db.CreateCatalogConnectionParams{
		ID: connID, Name: "lake", Type: "polaris", Url: "http://polaris.test", Config: []byte(`{}`),
	}); err != nil {
		t.Fatal(err)
	}

	// Two of them: absent Trino names must not collide in the unique key.
	for _, name := range []string{"sales", "ops"} {
		err := r.TxCatalogWrite(ctx, func(tx *Repo) error {
			c, err := tx.CreateCatalog(ctx, db.CreateCatalogParams{
				ConnectionID: connID, Name: name, Warehouse: strPtr(name), Connector: strPtr("iceberg"),
			})
			if err != nil {
				return err
			}
			_, err = tx.UpsertWorkspaceCatalogGrant(ctx, db.UpsertWorkspaceCatalogGrantParams{WorkspaceID: ws.ID, CatalogID: c.ID, GrantedBy: owner.ID})
			return err
		})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	got, err := r.ListCatalogsByConnection(ctx, connID)
	if err != nil || len(got) != 2 {
		t.Fatalf("catalogs = %+v, %v", got, err)
	}
	for _, c := range got {
		if c.TrinoCatalogName != nil || c.ClusterID.Valid || c.Origin != "source" || c.WarehouseName() != c.Name {
			t.Errorf("catalog = %+v", c)
		}
	}
}
