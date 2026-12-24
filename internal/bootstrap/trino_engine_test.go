package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	"gorm.io/gorm"
)

type fakeEngineStore struct {
	engine     *db.GetDefaultTrinoEngineRow
	cluster    *db.TrinoCluster
	takenNames map[string]bool

	createdConn []db.CreateCatalogConnectionParams
	updated     []db.UpdateCatalogConnectionParams
	engines     []db.CreateEngineParams
	links       []db.LinkTrinoClusterEngineParams

	named          []db.Engine
	use            string
	useErr         error
	deletedEngines []db.UUID
	deletedConns   []db.UUID
}

func (f *fakeEngineStore) LockDefaultTrinoCluster(context.Context) error { return nil }

func (f *fakeEngineStore) ListEngines(context.Context) ([]db.Engine, error) { return f.named, nil }

func (f *fakeEngineStore) EngineUse(context.Context, db.UUID, db.UUID, db.UUID) (string, error) {
	return f.use, f.useErr
}

func (f *fakeEngineStore) DeleteEngine(_ context.Context, id db.UUID) error {
	f.deletedEngines = append(f.deletedEngines, id)
	return nil
}

func (f *fakeEngineStore) DeleteCatalogConnection(_ context.Context, id db.UUID) error {
	f.deletedConns = append(f.deletedConns, id)
	return nil
}

func (f *fakeEngineStore) GetDefaultTrinoEngine(context.Context) (db.GetDefaultTrinoEngineRow, error) {
	if f.engine == nil {
		return db.GetDefaultTrinoEngineRow{}, db.ErrNoRows
	}
	return *f.engine, nil
}

func (f *fakeEngineStore) GetDefaultTrinoCluster(context.Context) (db.TrinoCluster, error) {
	if f.cluster == nil {
		return db.TrinoCluster{}, db.ErrNoRows
	}
	return *f.cluster, nil
}

func (f *fakeEngineStore) CatalogConnectionNameExists(_ context.Context, name string) (bool, error) {
	return f.takenNames[name], nil
}

func (f *fakeEngineStore) CreateCatalogConnection(_ context.Context, p db.CreateCatalogConnectionParams) (db.CatalogConnection, error) {
	f.createdConn = append(f.createdConn, p)
	return db.CatalogConnection{ID: p.ID, Name: p.Name, Type: p.Type}, nil
}

func (f *fakeEngineStore) UpdateCatalogConnection(_ context.Context, p db.UpdateCatalogConnectionParams) (db.CatalogConnection, error) {
	f.updated = append(f.updated, p)
	return db.CatalogConnection{}, nil
}

func (f *fakeEngineStore) CreateEngine(_ context.Context, p db.CreateEngineParams) (db.Engine, error) {
	f.engines = append(f.engines, p)
	return db.Engine{ID: db.UUID{Bytes: [16]byte{9}, Valid: true}, Name: p.Name}, nil
}

func (f *fakeEngineStore) LinkTrinoClusterEngine(_ context.Context, p db.LinkTrinoClusterEngineParams) error {
	f.links = append(f.links, p)
	return nil
}

func defaultEngine(url string, owner db.UUID) *db.GetDefaultTrinoEngineRow {
	cfg, _ := json.Marshal(map[string]string{"url": url})
	return &db.GetDefaultTrinoEngineRow{
		Engine: db.Engine{Name: "default"},
		CatalogConnection: db.CatalogConnection{
			ID: db.UUID{Bytes: [16]byte{1}, Valid: true}, Url: url, Config: cfg, CreatedBy: owner,
		},
	}
}

func TestEnsureDefaultTrinoEngine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("creates the engine when the cluster has none", func(t *testing.T) {
		t.Parallel()
		f := &fakeEngineStore{cluster: &db.TrinoCluster{ID: db.UUID{Bytes: [16]byte{2}, Valid: true}, Name: "default"}, takenNames: map[string]bool{"trino-default": true}}
		if err := EnsureDefaultTrinoEngine(ctx, discard, f, DefaultTrinoEngine{URL: "http://trino:8080"}); err != nil {
			t.Fatal(err)
		}
		if len(f.createdConn) != 1 || f.createdConn[0].Name != "trino-default-2" || f.createdConn[0].Type != "trino" ||
			f.createdConn[0].CreatedBy.Valid || string(f.createdConn[0].Config) != `{"url":"http://trino:8080"}` {
			t.Fatalf("connection = %+v", f.createdConn)
		}
		if len(f.engines) != 1 || f.engines[0].Kind != "trino" || f.engines[0].Class != "federated" || f.engines[0].IdentityMode != "impersonation" {
			t.Fatalf("engine = %+v", f.engines)
		}
		if len(f.links) != 1 || f.links[0].ID != f.cluster.ID {
			t.Fatalf("links = %+v", f.links)
		}
	})

	t.Run("updates the system engine's url", func(t *testing.T) {
		t.Parallel()
		f := &fakeEngineStore{engine: defaultEngine("http://trino:8080", db.UUID{})}
		if err := EnsureDefaultTrinoEngine(ctx, discard, f, DefaultTrinoEngine{URL: "http://localhost:8088"}); err != nil {
			t.Fatal(err)
		}
		if len(f.updated) != 1 || *f.updated[0].Url != "http://localhost:8088" || string(f.updated[0].Config) != `{"url":"http://localhost:8088"}` {
			t.Fatalf("updates = %+v", f.updated)
		}
	})

	t.Run("no write when the url already matches", func(t *testing.T) {
		t.Parallel()
		f := &fakeEngineStore{engine: defaultEngine("http://trino:8080", db.UUID{})}
		if err := EnsureDefaultTrinoEngine(ctx, discard, f, DefaultTrinoEngine{URL: "http://trino:8080"}); err != nil {
			t.Fatal(err)
		}
		if len(f.updated)+len(f.createdConn) != 0 {
			t.Fatal("unexpected write")
		}
	})

	t.Run("a user-owned connection is left alone", func(t *testing.T) {
		t.Parallel()
		f := &fakeEngineStore{engine: defaultEngine("https://trino.prod", db.UUID{Bytes: [16]byte{7}, Valid: true})}
		if err := EnsureDefaultTrinoEngine(ctx, discard, f, DefaultTrinoEngine{URL: "http://localhost:8088"}); err != nil {
			t.Fatal(err)
		}
		if len(f.updated) != 0 {
			t.Fatal("TRINO_URL overwrote a connection a user manages")
		}
	})

	t.Run("no cluster, nothing to do", func(t *testing.T) {
		t.Parallel()
		f := &fakeEngineStore{}
		if err := EnsureDefaultTrinoEngine(ctx, discard, f, DefaultTrinoEngine{URL: "http://trino:8080"}); err != nil {
			t.Fatal(err)
		}
		if len(f.createdConn)+len(f.engines) != 0 {
			t.Fatal("created an engine without a cluster")
		}
	})
}

func TestEnsureDefaultTrinoEngine_Identities(t *testing.T) {
	t.Parallel()
	f := &fakeEngineStore{engine: defaultEngine("http://trino:8080", db.UUID{})}
	env := DefaultTrinoEngine{URL: "http://trino:8080", ServiceUser: "svc", AdminUser: "adm"}
	if err := EnsureDefaultTrinoEngine(context.Background(), discard, f, env); err != nil {
		t.Fatal(err)
	}
	if len(f.updated) != 1 || string(f.updated[0].Config) != `{"admin_user":"adm","service_user":"svc","url":"http://trino:8080"}` {
		t.Fatalf("updates = %+v", f.updated)
	}
}

// fakeSeal stands in for the keyring: it records what it sealed.
func fakeSeal(sealed *[]string, ids *[]db.UUID) func([]byte, db.UUID) (string, error) {
	return func(plain []byte, id db.UUID) (string, error) {
		*sealed = append(*sealed, string(plain))
		*ids = append(*ids, id)
		return "sealed", nil
	}
}

// TestEnsureDefaultTrinoEngine_Authenticated (#646): with a password the
// connection logs in as the admin user and stores a sealed reference to the
// environment variable, never the password; the CA bundle is kept in config.
func TestEnsureDefaultTrinoEngine_Authenticated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("create", func(t *testing.T) {
		t.Parallel()
		var sealed []string
		var ids []db.UUID
		f := &fakeEngineStore{cluster: &db.TrinoCluster{Name: "default"}}
		env := DefaultTrinoEngine{URL: "https://trino:8443", AdminUser: "adm", Password: true, CA: "PEM", Seal: fakeSeal(&sealed, &ids)}
		if err := EnsureDefaultTrinoEngine(ctx, discard, f, env); err != nil {
			t.Fatal(err)
		}
		c := f.createdConn[0]
		if len(ids) != 1 || ids[0] != c.ID {
			t.Fatalf("sealed for %v, connection %v: the AAD must be the connection id", ids, c.ID)
		}
		if c.CredentialsEnc == nil || *c.CredentialsEnc != "sealed" {
			t.Fatalf("credentials = %v", c.CredentialsEnc)
		}
		if len(sealed) != 1 || sealed[0] != `{"password":"@baleia-secret[env:BALEIA_TRINO_PASSWORD]"}` {
			t.Fatalf("sealed = %q", sealed)
		}
		if string(c.Config) != `{"admin_user":"adm","ca_cert":"PEM","url":"https://trino:8443","username":"adm"}` {
			t.Fatalf("config = %s", c.Config)
		}
	})

	t.Run("every start reseals the reference over stored credentials", func(t *testing.T) {
		t.Parallel()
		var sealed []string
		var ids []db.UUID
		f := &fakeEngineStore{engine: defaultEngine("https://trino:8443", db.UUID{})}
		// A password someone stored on the connection through the API.
		stored := "stored-literal"
		f.engine.CatalogConnection.CredentialsEnc = &stored
		f.engine.CatalogConnection.Config = []byte(`{"admin_user":"adm","url":"https://trino:8443","username":"adm"}`)
		env := DefaultTrinoEngine{URL: "https://trino:8443", AdminUser: "adm", Password: true, Seal: fakeSeal(&sealed, &ids)}
		for range 2 {
			if err := EnsureDefaultTrinoEngine(ctx, discard, f, env); err != nil {
				t.Fatal(err)
			}
		}
		if len(f.updated) != 2 || len(sealed) != 2 {
			t.Fatalf("updates = %+v, sealed = %q", f.updated, sealed)
		}
		for i, u := range f.updated {
			if u.CredentialsEnc == nil || *u.CredentialsEnc != "sealed" || ids[i] != f.engine.CatalogConnection.ID {
				t.Fatalf("update %d = %+v", i, u)
			}
		}
	})

	t.Run("unset removes the login and CA", func(t *testing.T) {
		t.Parallel()
		f := &fakeEngineStore{engine: defaultEngine("https://trino:8443", db.UUID{})}
		f.engine.CatalogConnection.Config = []byte(`{"url":"https://trino:8443","username":"adm","ca_cert":"PEM"}`)
		if err := EnsureDefaultTrinoEngine(ctx, discard, f, DefaultTrinoEngine{URL: "https://trino:8443"}); err != nil {
			t.Fatal(err)
		}
		if len(f.updated) != 1 || string(f.updated[0].Config) != `{"url":"https://trino:8443"}` || f.updated[0].CredentialsEnc != nil {
			t.Fatalf("updates = %+v", f.updated)
		}
	})

	t.Run("a password needs the keyring", func(t *testing.T) {
		t.Parallel()
		f := &fakeEngineStore{cluster: &db.TrinoCluster{Name: "default"}}
		if err := EnsureDefaultTrinoEngine(ctx, discard, f, DefaultTrinoEngine{URL: "https://trino:8443", Password: true}); err == nil {
			t.Fatal("want an error without Seal")
		}
	})
}

func TestEnsureDefaultTrinoEngine_NoTrino(t *testing.T) {
	t.Parallel()
	owner := db.UUID{Bytes: [16]byte{7}, Valid: true}
	cluster := func() *db.TrinoCluster {
		return &db.TrinoCluster{ID: db.UUID{Bytes: [16]byte{2}, Valid: true}, Name: "default"}
	}
	engineOwned := defaultEngine("http://trino:8080", db.UUID{})
	engineOwned.Engine.CreatedBy = owner
	for _, tt := range []struct {
		name        string
		store       *fakeEngineStore
		wantRemoved bool
		wantErr     bool
	}{
		{name: "no default engine", store: &fakeEngineStore{cluster: cluster()}},
		{name: "unused system engine", store: &fakeEngineStore{cluster: cluster(), engine: defaultEngine("http://trino:8080", db.UUID{})}, wantRemoved: true},
		{name: "connection a user owns", store: &fakeEngineStore{cluster: cluster(), engine: defaultEngine("http://trino:8080", owner)}},
		{name: "engine a user created", store: &fakeEngineStore{cluster: cluster(), engine: engineOwned}},
		{name: "engine in use", store: &fakeEngineStore{cluster: cluster(), engine: defaultEngine("http://trino:8080", db.UUID{}), use: "catalog bindings"}},
		{name: "removed by another replica meanwhile", store: &fakeEngineStore{cluster: cluster(), engine: defaultEngine("http://trino:8080", db.UUID{}), useErr: db.ErrNoRows}},
		{name: "use unknown", store: &fakeEngineStore{cluster: cluster(), engine: defaultEngine("http://trino:8080", db.UUID{}), useErr: errors.New("down")}, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := tt.store
			err := EnsureDefaultTrinoEngine(t.Context(), discard, f, DefaultTrinoEngine{})
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, want error %v", err, tt.wantErr)
			}
			if len(f.createdConn)+len(f.updated)+len(f.engines) != 0 {
				t.Fatal("unexpected write")
			}
			if removed := len(f.deletedEngines) == 1 && len(f.deletedConns) == 1; removed != tt.wantRemoved {
				t.Fatalf("removed = %v, want %v", removed, tt.wantRemoved)
			}
			if !tt.wantRemoved {
				if len(f.links)+len(f.deletedEngines)+len(f.deletedConns) != 0 {
					t.Fatalf("unexpected writes: links %d engines %d connections %d", len(f.links), len(f.deletedEngines), len(f.deletedConns))
				}
				return
			}
			if len(f.links) != 1 || f.links[0].ID != f.cluster.ID || f.links[0].EngineID.Valid {
				t.Fatalf("links = %+v, want the cluster unlinked", f.links)
			}
		})
	}
}

// TestEnsureDefaultTrinoEngine_TakenName: once the default engine is removed,
// its name is free for anyone, and TRINO_URL coming back must not fail on it.
func TestEnsureDefaultTrinoEngine_TakenName(t *testing.T) {
	t.Parallel()
	f := &fakeEngineStore{
		cluster: &db.TrinoCluster{ID: db.UUID{Bytes: [16]byte{2}, Valid: true}, Name: "default"},
		named:   []db.Engine{{Name: "Default"}, {Name: "default-2"}},
	}
	if err := EnsureDefaultTrinoEngine(t.Context(), discard, f, DefaultTrinoEngine{URL: "http://trino:8080"}); err != nil {
		t.Fatal(err)
	}
	if len(f.engines) != 1 || f.engines[0].Name != "default-3" {
		t.Fatalf("engine = %+v", f.engines)
	}
}

// TestDefaultTrinoEngine_RemovedAndRestored runs the round trip on a real
// database, where the foreign keys decide the order of the deletes (#1425).
func TestDefaultTrinoEngine_RemovedAndRestored(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	gdb := testdb.New(t)
	store := repo.New(gdb)
	ensure := func(url string) {
		t.Helper()
		err := gdb.Transaction(func(tx *gorm.DB) error {
			return EnsureDefaultTrinoEngine(ctx, discard, repo.New(tx), DefaultTrinoEngine{URL: url})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	count := func() (engines, connections int) {
		t.Helper()
		e, err := store.ListEngines(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var n int64
		if err := gdb.Model(&model.CatalogConnection{}).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return len(e), int(n)
	}

	// The migrations seed the default engine, even on an empty database.
	if e, c := count(); e != 1 || c != 1 {
		t.Fatalf("seed: %d engines, %d connections", e, c)
	}
	ensure("")
	if e, c := count(); e != 0 || c != 0 {
		t.Fatalf("removal: %d engines, %d connections", e, c)
	}
	cluster, err := store.GetDefaultTrinoCluster(ctx)
	if err != nil || cluster.EngineID.Valid {
		t.Fatalf("cluster = %+v, %v; want it kept and unlinked", cluster, err)
	}
	ensure("") // idempotent

	ensure("http://trino:8080")
	row, err := store.GetDefaultTrinoEngine(ctx)
	if err != nil || row.Engine.Name != "default" || row.CatalogConnection.Url != "http://trino:8080" {
		t.Fatalf("restored = %+v, %v", row, err)
	}

	if _, err := store.SetEngineMaxRunningTotal(ctx, db.SetEngineMaxRunningTotalParams{ID: row.Engine.ID, MaxRunningTotal: new(int32(3))}); err != nil {
		t.Fatal(err)
	}
	ensure("")
	if e, c := count(); e != 1 || c != 1 {
		t.Fatalf("in use: %d engines, %d connections", e, c)
	}
}

// gatedStore holds each transaction after it has read the default engine until
// all of them have, so they overlap the way two replicas starting together do.
// The wait is bounded: a transaction that is made to queue before reading must
// not stall the one ahead of it.
type gatedStore struct {
	*repo.Repo
	arrived *sync.WaitGroup
}

func (s gatedStore) GetDefaultTrinoEngine(ctx context.Context) (db.GetDefaultTrinoEngineRow, error) {
	row, err := s.Repo.GetDefaultTrinoEngine(ctx)
	s.arrived.Done()
	all := make(chan struct{})
	go func() { s.arrived.Wait(); close(all) }()
	select {
	case <-all:
	case <-time.After(300 * time.Millisecond):
	}
	return row, err
}

// TestDefaultTrinoEngine_ConcurrentReplicas: API replicas starting together
// all succeed, and leave one engine or none, never two (#1425).
func TestDefaultTrinoEngine_ConcurrentReplicas(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	gdb := testdb.New(t)
	const replicas = 3

	start := func(url string) {
		t.Helper()
		var arrived sync.WaitGroup
		arrived.Add(replicas)
		errs := make(chan error, replicas)
		for range replicas {
			go func() {
				errs <- gdb.Transaction(func(tx *gorm.DB) error {
					return EnsureDefaultTrinoEngine(ctx, discard, gatedStore{repo.New(tx), &arrived}, DefaultTrinoEngine{URL: url})
				})
			}()
		}
		for range replicas {
			if err := <-errs; err != nil {
				t.Errorf("TRINO_URL=%q: %v", url, err)
			}
		}
	}
	want := func(n int64) {
		t.Helper()
		for _, m := range []any{&model.Engine{}, &model.CatalogConnection{}} {
			var got int64
			if err := gdb.Model(m).Count(&got).Error; err != nil {
				t.Fatal(err)
			}
			if got != n {
				t.Errorf("%T rows = %d, want %d", m, got, n)
			}
		}
	}

	start("") // the migrations seeded the engine
	want(0)
	start("http://trino:8080")
	want(1)
}
