package queryengine_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/fake"
)

type store struct {
	row *db.GetEngineWithConnectionRow
}

func (s *store) GetDefaultTrinoEngine(context.Context) (db.GetDefaultTrinoEngineRow, error) {
	if s.row == nil {
		return db.GetDefaultTrinoEngineRow{}, pgx.ErrNoRows
	}
	return db.GetDefaultTrinoEngineRow{Engine: s.row.Engine, CatalogConnection: s.row.CatalogConnection}, nil
}

func (s *store) GetEngineWithConnection(context.Context, db.UUID) (db.GetEngineWithConnectionRow, error) {
	if s.row == nil {
		return db.GetEngineWithConnectionRow{}, pgx.ErrNoRows
	}
	return *s.row, nil
}

var engineID = db.UUID{Bytes: [16]byte{0xE1}, Valid: true}

func engineRow(kind string, updated time.Time, readOnlyCreds bool) *db.GetEngineWithConnectionRow {
	return &db.GetEngineWithConnectionRow{
		Engine: db.Engine{ID: engineID, Name: "e", Kind: kind, Class: "direct", IdentityMode: "connection", Enabled: true,
			UpdatedAt: db.Timestamptz{Time: updated, Valid: true}},
		CatalogConnection: db.CatalogConnection{ID: db.UUID{Bytes: [16]byte{0xC1}, Valid: true}, Type: kind,
			Config: []byte(`{"url":"fake://"}`), CredentialsReadOnly: readOnlyCreds},
	}
}

func newManager(t *testing.T, s *store) (*queryengine.Manager, *connections.Dialer) {
	t.Helper()
	d, err := connections.NewDialer(connections.DialerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return queryengine.NewManager(s, nil, nil, d, testKinds(t)), d
}

// testKinds is the registry the manager tests build engines from.
func testKinds(t *testing.T) *queryengine.Registry {
	t.Helper()
	readOnlyNone := queryengine.KindSpec{Name: readOnlyNoneKind, Class: queryengine.ClassDirect, Factory: func(_ context.Context, row queryengine.EngineRow, _ connections.Config, d *connections.Dialer) (queryengine.Engine, error) {
		return fake.New(fake.Options{ID: row.ID, Dialer: d, ReadOnly: queryengine.ReadOnlyNone}), nil
	}}
	r, err := queryengine.NewRegistry(fake.Spec(), readOnlyNone)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// unwrap reaches the fake behind the manager's wrapper.
func unwrap(t *testing.T, e queryengine.Engine) *fake.Engine {
	t.Helper()
	type inner interface{ Unwrap() queryengine.Engine }
	if w, ok := e.(inner); ok {
		e = w.Unwrap()
	}
	f, ok := e.(*fake.Engine)
	if !ok {
		t.Fatalf("engine is %T", e)
	}
	return f
}

func TestManager_UsesDialer(t *testing.T) {
	t.Parallel()
	m, d := newManager(t, &store{row: engineRow(fake.Kind, time.Unix(1, 0), false)})
	e, err := m.Get(context.Background(), engineID)
	if err != nil {
		t.Fatal(err)
	}
	if unwrap(t, e).Dialer() != d {
		t.Fatal("the factory did not receive the shared dialer")
	}
}

func TestManager_RebuildsOnUpdate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := &store{row: engineRow(fake.Kind, time.Unix(1, 0), false)}
	m, _ := newManager(t, s)

	first, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := m.Get(ctx, engineID)
	if unwrap(t, again) != unwrap(t, first) {
		t.Fatal("an unchanged row built a new instance")
	}

	sess, err := first.OpenSession(ctx, queryengine.SessionSpec{})
	if err != nil {
		t.Fatal(err)
	}
	s.row = engineRow(fake.Kind, time.Unix(2, 0), false)
	second, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	if unwrap(t, second) == unwrap(t, first) {
		t.Fatal("a changed row reused the old instance")
	}
	if unwrap(t, first).Closed() {
		t.Fatal("the old instance closed while a session was open")
	}
	if _, err := first.OpenSession(ctx, queryengine.SessionSpec{}); queryengine.CodeOf(err) != queryengine.CodeUnavailable {
		t.Fatalf("new session on a replaced instance: %v", err)
	}
	sess.Close()
	if !unwrap(t, first).Closed() {
		t.Fatal("the old instance stayed open after its last session closed")
	}
	if unwrap(t, second).Closed() {
		t.Fatal("the new instance was closed")
	}
}

// TestManager_RebuildsOnConnectionUpdate: a connection change (the default
// Trino URL is rewritten by the bootstrap without touching the engine row)
// must retire the cached engine, or a worker that cached the engine first
// keeps serving the stale endpoint until it restarts.
func TestManager_RebuildsOnConnectionUpdate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := &store{row: engineRow(fake.Kind, time.Unix(1, 0), false)}
	m, _ := newManager(t, s)

	first, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	s.row.CatalogConnection.UpdatedAt = db.Timestamptz{Time: time.Unix(2, 0), Valid: true}
	second, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	if unwrap(t, second) == unwrap(t, first) {
		t.Fatal("a changed connection reused the old instance")
	}
	third, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	if unwrap(t, third) != unwrap(t, second) {
		t.Fatal("an unchanged row built a new instance")
	}
}

func TestReadOnlyUnsupportedRejected(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m, _ := newManager(t, &store{row: engineRow(readOnlyNoneKind, time.Unix(1, 0), false)})
	e, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.OpenSession(ctx, queryengine.SessionSpec{ReadOnly: true}); queryengine.CodeOf(err) != queryengine.CodeReadOnly {
		t.Fatalf("err = %v, want read_only_unsupported", err)
	}
	s, err := e.OpenSession(ctx, queryengine.SessionSpec{})
	if err != nil {
		t.Fatalf("a read-write session must still open: %v", err)
	}
	s.Close()
}

func TestReadOnlyUnsupportedAllowedWithAssertion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m, _ := newManager(t, &store{row: engineRow(readOnlyNoneKind, time.Unix(1, 0), true)})
	e, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	s, err := e.OpenSession(ctx, queryengine.SessionSpec{ReadOnly: true})
	if err != nil {
		t.Fatalf("read-only credentials asserted: %v", err)
	}
	s.Close()
}

func TestUserSessionRequiresCatalogScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m, _ := newManager(t, &store{row: engineRow(fake.Kind, time.Unix(1, 0), false)})
	e, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	// A user identity without a scope is rejected: a missing call site would
	// otherwise run with no reach (ADR 0018 §5).
	if _, err := e.OpenSession(ctx, queryengine.SessionSpec{
		Identity: queryengine.Identity{UserID: "u_123"},
	}); queryengine.CodeOf(err) != queryengine.CodeScopeMissing {
		t.Fatalf("err = %v, want catalog_scope_missing", err)
	}
	// A fixed scope satisfies the invariant.
	s, err := e.OpenSession(ctx, queryengine.SessionSpec{
		Identity:        queryengine.Identity{UserID: "u_123"},
		AllowedCatalogs: []string{"lake"},
	})
	if err != nil {
		t.Fatalf("a scoped user session must open: %v", err)
	}
	_ = s.Close()
	// A source-only scope satisfies the invariant (the script execution path
	// sends no fixed list, only execscope.For).
	s, err = e.OpenSession(ctx, queryengine.SessionSpec{
		Identity:              queryengine.Identity{UserID: "u_123"},
		AllowedCatalogsSource: func(context.Context) ([]string, error) { return []string{"lake"}, nil },
	})
	if err != nil {
		t.Fatalf("a source-scoped user session must open: %v", err)
	}
	_ = s.Close()
	// A nonnil empty fixed scope satisfies the invariant and is fail-closed
	// (the guard allows no catalog), so it must not be rejected as missing.
	s, err = e.OpenSession(ctx, queryengine.SessionSpec{
		Identity:        queryengine.Identity{UserID: "u_123"},
		AllowedCatalogs: []string{},
	})
	if err != nil {
		t.Fatalf("an empty-but-set scope must open: %v", err)
	}
	_ = s.Close()
	// The service identity (no UserID) is exempt.
	s, err = e.OpenSession(ctx, queryengine.SessionSpec{})
	if err != nil {
		t.Fatalf("the service identity must open: %v", err)
	}
	_ = s.Close()
}

func TestManager_Refuses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	disabled := engineRow(fake.Kind, time.Unix(1, 0), false)
	disabled.Engine.Enabled = false
	cases := map[string]struct {
		row  *db.GetEngineWithConnectionRow
		code queryengine.ErrorCode
		err  error
	}{
		"missing engine":  {nil, queryengine.CodeNotFound, nil},
		"disabled engine": {disabled, queryengine.CodeUnavailable, nil},
		"unknown kind":    {engineRow("nope", time.Unix(1, 0), false), "", queryengine.ErrKindNotRegistered},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, _ := newManager(t, &store{row: c.row})
			_, err := m.Get(ctx, engineID)
			if c.err != nil {
				if !errors.Is(err, c.err) {
					t.Fatalf("err = %v, want %v", err, c.err)
				}
				return
			}
			if queryengine.CodeOf(err) != c.code {
				t.Fatalf("err = %v, want %s", err, c.code)
			}
		})
	}
}

const readOnlyNoneKind = "fake-readonly-none"

type multiStore map[[16]byte]*db.GetEngineWithConnectionRow

func (s multiStore) GetDefaultTrinoEngine(context.Context) (db.GetDefaultTrinoEngineRow, error) {
	return db.GetDefaultTrinoEngineRow{}, pgx.ErrNoRows
}

func (s multiStore) GetEngineWithConnection(_ context.Context, id db.UUID) (db.GetEngineWithConnectionRow, error) {
	r, ok := s[id.Bytes]
	if !ok {
		return db.GetEngineWithConnectionRow{}, pgx.ErrNoRows
	}
	return *r, nil
}

// TestManager_SeveralInstancesAndKinds: two engines of one kind and one of
// another run side by side through the same manager.
func TestManager_SeveralInstancesAndKinds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := multiStore{}
	ids := []db.UUID{}
	for i, kind := range []string{fake.Kind, fake.Kind, readOnlyNoneKind} {
		id := db.UUID{Bytes: [16]byte{0xE0, byte(i)}, Valid: true}
		r := engineRow(kind, time.Unix(1, 0), false)
		r.Engine.ID = id
		s[id.Bytes] = r
		ids = append(ids, id)
	}
	d, _ := connections.NewDialer(connections.DialerOptions{})
	m := queryengine.NewManager(s, nil, nil, d, testKinds(t))
	seen := map[*fake.Engine]bool{}
	for _, id := range ids {
		e, err := m.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		tbl, err := queryengine.Collect(ctx, e, queryengine.SessionSpec{}, "SELECT COUNT", 10)
		if err != nil {
			t.Fatal(err)
		}
		tbl.Release()
		seen[unwrap(t, e)] = true
	}
	if len(seen) != 3 {
		t.Fatalf("%d distinct instances, want 3", len(seen))
	}
}

func TestManager_DefaultTrinoAndCollectStrings(t *testing.T) {
	t.Parallel()
	m, _ := newManager(t, &store{row: engineRow(fake.Kind, time.Unix(1, 0), false)})
	e, err := m.DefaultTrino(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := queryengine.CollectStrings(context.Background(), e, queryengine.SessionSpec{}, "ROWS 3", 10)
	if err != nil || len(rows) != 3 || rows[2][0] != "2" {
		t.Fatalf("rows = %v, %v", rows, err)
	}
	none, _ := newManager(t, &store{})
	if _, err := none.DefaultTrino(context.Background()); queryengine.CodeOf(err) != queryengine.CodeUnavailable {
		t.Fatalf("no default engine: %v", err)
	}
}

type fakeCreds struct {
	token     string
	userToken string
	err       error
	seen      queryengine.SessionSpec
}

func (f *fakeCreds) CatalogToken(_ context.Context, _ string, spec queryengine.SessionSpec) (string, error) {
	f.seen = spec
	return f.token, f.err
}

func (f *fakeCreds) UserToken(context.Context, queryengine.SessionSpec) (string, error) {
	return f.userToken, f.err
}

// TestManager_PerUserToken: a per-user engine gets the user's token, not the
// connection's, and renews it; once there is none, the renewal refuses.
func TestManager_PerUserToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	row := engineRow(fake.Kind, time.Unix(1, 0), false)
	row.Engine.IdentityMode = queryengine.IdentityPerUser
	m, _ := newManager(t, &store{row: row})
	creds := &fakeCreds{token: "the connection's", userToken: "the user's"}
	m.SetCatalogCredentials(creds)
	e, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	s, err := e.OpenSession(ctx, queryengine.SessionSpec{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	spec := unwrap(t, e).LastSpec()
	if spec.CatalogToken != "the user's" {
		t.Errorf("CatalogToken = %q, want the user's", spec.CatalogToken)
	}
	creds.userToken = "renewed"
	if got, err := spec.CatalogTokenSource(ctx); err != nil || got != "renewed" {
		t.Errorf("renewal = %q, %v; want the renewed token", got, err)
	}
	creds.userToken = ""
	if got, err := spec.CatalogTokenSource(ctx); got != "" || queryengine.CodeOf(err) != queryengine.CodeUserSignInRequired {
		t.Errorf("renewal without a token = %q, %v; want user_sign_in_required", got, err)
	}
}

// TestManager_PerUserRefusal: a refused open of a per-user engine is not
// counted as a session, so the instance still closes.
func TestManager_PerUserRefusal(t *testing.T) {
	t.Parallel()
	for name, creds := range map[string]queryengine.CatalogCredentials{
		"no credentials configured": nil,
		"no token of their own":     &fakeCreds{token: "the connection's"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			row := engineRow(fake.Kind, time.Unix(1, 0), false)
			row.Engine.IdentityMode = queryengine.IdentityPerUser
			m, _ := newManager(t, &store{row: row})
			m.SetCatalogCredentials(creds)
			e, err := m.Get(context.Background(), engineID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.OpenSession(context.Background(), queryengine.SessionSpec{}); queryengine.CodeOf(err) != queryengine.CodeUserSignInRequired {
				t.Fatalf("OpenSession = %v, want user_sign_in_required", err)
			}
			m.Close()
			if !unwrap(t, e).Closed() {
				t.Error("the refused session is still counted")
			}
		})
	}
}

// TestManager_CatalogToken (#648): every session gets its CatalogToken from
// the manager's credentials, never from the caller, and a failure to get one
// fails the session.
func TestManager_CatalogToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m, _ := newManager(t, &store{row: engineRow(fake.Kind, time.Unix(1, 0), false)})
	creds := &fakeCreds{token: "from-creds"}
	m.SetCatalogCredentials(creds)
	e, err := m.Get(ctx, engineID)
	if err != nil {
		t.Fatal(err)
	}
	s, err := e.OpenSession(ctx, queryengine.SessionSpec{Catalog: "lake", CatalogToken: "from-caller", Identity: queryengine.Identity{Principal: "p1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if got := unwrap(t, e).LastSpec().CatalogToken; got != "from-creds" {
		t.Errorf("CatalogToken = %q", got)
	}
	if creds.seen.Catalog != "lake" || creds.seen.Identity.Principal != "p1" || creds.seen.CatalogToken != "" {
		t.Errorf("credentials saw %+v", creds.seen)
	}

	creds.err = errors.New("token endpoint down")
	if _, err := e.OpenSession(ctx, queryengine.SessionSpec{}); err == nil {
		t.Fatal("want the credentials error")
	}
}

func TestManager_ExpressionTypesUnsupported(t *testing.T) {
	t.Parallel()
	m, _ := newManager(t, &store{row: engineRow(fake.Kind, time.Unix(1, 0), false)})
	e, err := m.Get(context.Background(), engineID)
	if err != nil {
		t.Fatal(err)
	}
	typer, ok := queryengine.As[interface {
		ExpressionTypes(context.Context, []string, []string) ([]string, error)
	}](e)
	if !ok {
		t.Fatal("the manager's engine has no ExpressionTypes")
	}
	_, err = typer.ExpressionTypes(context.Background(), []string{"c", "s", "t"}, []string{"true"})
	if queryengine.CodeOf(err) != queryengine.CodeNotSupported {
		t.Fatalf("err = %v, want not_supported", err)
	}
}

func TestManagerSessionMove(t *testing.T) {
	t.Parallel()
	spec := fake.Spec()
	spec.SessionMove = func(string) (string, string) { return "c", "s" }
	kinds, err := queryengine.NewRegistry(spec)
	if err != nil {
		t.Fatal(err)
	}
	m := queryengine.NewManager(nil, nil, nil, nil, kinds)
	move := m.SessionMove(spec.Name)
	if move == nil {
		t.Fatal("no SessionMove for a kind that has one")
	}
	if c, s := move("USE c.s"); c != "c" || s != "s" {
		t.Errorf("SessionMove = %q, %q", c, s)
	}
	if m.SessionMove("unknown") != nil {
		t.Error("SessionMove of an unknown kind is not nil")
	}
}
