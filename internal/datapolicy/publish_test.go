package datapolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
)

// memStore is an in-memory PublishStore.
type memStore struct {
	mu        sync.Mutex
	policies  map[uuid.UUID][]Policy
	regos     map[uuid.UUID]RegoDraft
	revisions map[uuid.UUID]Revision
	pointer   uuid.UUID
	subjects  []SubjectSource
	tags      map[string]map[string]map[string]map[string][]string
	columns   map[string]CatalogColumns
	// onListColumns runs at the start of every ListCatalogColumns call, under
	// the store lock, so a test can change the columns between two reads.
	onListColumns func(*memStore)
	// raceOnce publishes another revision before the next publish lands.
	raceOnce func()
}

func newMemStore() *memStore {
	return &memStore{
		policies: map[uuid.UUID][]Policy{}, regos: map[uuid.UUID]RegoDraft{}, revisions: map[uuid.UUID]Revision{},
		columns: map[string]CatalogColumns{},
	}
}

func (m *memStore) GetRego(_ context.Context, id uuid.UUID) (RegoDraft, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	draft, ok := m.regos[id]
	if !ok {
		return RegoDraft{}, ErrNotFound
	}
	return draft, nil
}

func (m *memStore) ListByCatalog(_ context.Context, id uuid.UUID) ([]Policy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.policies[id], nil
}

func (m *memStore) PublishedRevision(context.Context) (Revision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pointer == uuid.Nil {
		return Revision{}, ErrNotFound
	}
	return m.revisions[m.pointer], nil
}

func (m *memStore) PublishRevision(_ context.Context, rev Revision, base uuid.UUID) (Revision, error) {
	if race := m.raceOnce; race != nil {
		m.raceOnce = nil
		race()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pointer != base {
		return Revision{}, ErrVersionConflict
	}
	rev.Number = int64(len(m.revisions) + 1)
	m.revisions[rev.ID] = rev
	m.pointer = rev.ID
	return rev, nil
}

func (m *memStore) GetRevision(_ context.Context, id uuid.UUID) (Revision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rev, ok := m.revisions[id]
	if !ok {
		return Revision{}, ErrNotFound
	}
	return rev, nil
}

func (m *memStore) ListSubjectSources(context.Context) ([]SubjectSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.subjects, nil
}

func (m *memStore) ListColumnTags(_ context.Context, _ []uuid.UUID) (map[string]map[string]map[string]map[string][]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tags, nil
}

func (m *memStore) ListCatalogColumns(_ context.Context, _ []uuid.UUID) (map[string]CatalogColumns, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.onListColumns != nil {
		m.onListColumns(m)
	}
	return m.columns, nil
}

type memObjects struct {
	mu      sync.Mutex
	objects map[string][]byte
	fail    error
}

func (o *memObjects) Put(_ context.Context, key string, data []byte, _ string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.fail != nil {
		return o.fail
	}
	if o.objects == nil {
		o.objects = map[string][]byte{}
	}
	o.objects[key] = data
	return nil
}

func (o *memObjects) GetReader(_ context.Context, key string) (io.ReadCloser, string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	data, ok := o.objects[key]
	if !ok {
		return nil, "", errors.New("no such object")
	}
	return io.NopCloser(bytes.NewReader(data)), bundleContentType, nil
}

func newPublisher(t *testing.T, store *memStore, objects *memObjects, now *time.Time) *Publisher {
	t.Helper()
	return &Publisher{
		Store: store, Objects: objects, Key: testKey(t), Lease: 24 * time.Hour, IdentityMode: "uuid",
		Trusted: map[string]bool{"baleia_admin": true},
		Views:   func(context.Context) (ViewInspection, error) { return ViewInspection{}, nil },
		Now:     func() time.Time { return *now },
	}
}

func contentOf(t *testing.T, rev Revision) Content {
	t.Helper()
	var c Content
	if err := json.Unmarshal(rev.Content, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPublisher_PublishCatalog(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales, hr := uuid.New(), uuid.New()
	store.policies[sales] = publishedPolicies(sales)
	store.policies[hr] = publishedPolicies(hr)
	ana := db.UUID{Bytes: uuid.New(), Valid: true}
	store.subjects = []SubjectSource{{UserID: ana, Email: "ana@x.io"}}
	by := uuid.New()

	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, by)
	if err != nil {
		t.Fatalf("PublishCatalog: %v", err)
	}
	if first.Reason != ReasonPublish || !first.NotAfter.Equal(now.Add(24*time.Hour)) || first.CreatedBy == nil || *first.CreatedBy != by {
		t.Fatalf("first revision = %+v", first)
	}
	if _, ok := objects.objects[BundleKey(first.ID)]; !ok {
		t.Fatal("the bundle was not stored under the revision's key")
	}
	c := contentOf(t, first)
	if _, ok := c.Catalogs[sales.String()]; !ok || len(c.Subjects) != 1 {
		t.Fatalf("content = %+v", c)
	}

	// Publishing another catalog keeps the first as published.
	second, err := p.PublishCatalog(ctx, hr, []string{"hr"}, ViewInspection{}, by)
	if err != nil {
		t.Fatal(err)
	}
	if c := contentOf(t, second); len(c.Catalogs) != 2 {
		t.Fatalf("catalogs after the second publish = %v", c.Catalogs)
	}

	// A catalog whose policies are all gone leaves the bundle.
	store.policies[hr] = nil
	third, err := p.PublishCatalog(ctx, hr, []string{"hr"}, ViewInspection{}, by)
	if err != nil {
		t.Fatal(err)
	}
	if c := contentOf(t, third); len(c.Catalogs) != 1 {
		t.Fatalf("catalogs after emptying hr = %v", c.Catalogs)
	}
}

func TestPublisher_Refusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()
	sales := uuid.New()
	refused := func(t *testing.T, err error, code string) {
		t.Helper()
		var r *RefusedError
		if !errors.As(err, &r) {
			t.Fatalf("err = %v, want a refusal", err)
		}
		for _, problem := range r.Problems {
			if problem.Code == code {
				return
			}
		}
		t.Fatalf("problems = %+v, want %s", r.Problems, code)
	}

	t.Run("invalid policy", func(t *testing.T) {
		t.Parallel()
		store := newMemStore()
		policies := publishedPolicies(sales)
		policies[0].Validation = ValidationInvalid
		store.policies[sales] = policies
		_, err := newPublisher(t, store, &memObjects{}, &now).PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
		refused(t, err, ProblemInvalid)
	})

	t.Run("a name another catalog has", func(t *testing.T) {
		t.Parallel()
		store := newMemStore()
		other := uuid.New()
		store.policies[sales], store.policies[other] = publishedPolicies(sales), publishedPolicies(other)
		p := newPublisher(t, store, &memObjects{}, &now)
		if _, err := p.PublishCatalog(ctx, other, []string{"lake"}, ViewInspection{}, uuid.New()); err != nil {
			t.Fatal(err)
		}
		_, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
		refused(t, err, ProblemNameConflict)
	})

	t.Run("views that cannot be read", func(t *testing.T) {
		t.Parallel()
		store := newMemStore()
		store.policies[sales] = publishedPolicies(sales)
		_, err := newPublisher(t, store, &memObjects{}, &now).PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{Uninspectable: []string{"hive"}}, uuid.New())
		refused(t, err, ProblemViewsUninspected)
	})

	t.Run("a trusted-owned DEFINER view", func(t *testing.T) {
		t.Parallel()
		store := newMemStore()
		store.policies[sales] = publishedPolicies(sales)
		views := ViewInspection{Views: []CatalogView{{
			Catalogs: []string{"lake"},
			View:     connections.View{Namespace: connections.Namespace{"sales"}, Name: "v", Owner: "baleia_admin", SQL: "SELECT * FROM orders"},
			Reads:    []TableName{NewTableName("lake", "sales", "orders")},
		}}}
		_, err := newPublisher(t, store, &memObjects{}, &now).PublishCatalog(ctx, sales, []string{"lake"}, views, uuid.New())
		refused(t, err, ProblemTrustedDefiner)
	})

	t.Run("object storage down publishes nothing", func(t *testing.T) {
		t.Parallel()
		store := newMemStore()
		store.policies[sales] = publishedPolicies(sales)
		_, err := newPublisher(t, store, &memObjects{fail: errors.New("down")}, &now).PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
		if err == nil || store.pointer != uuid.Nil {
			t.Fatalf("err = %v, pointer = %v; want an error and nothing published", err, store.pointer)
		}
	})
}

// TestPublisher_ConcurrentPublishKeepsBoth: a publish that loses the race for
// the pointer starts over from the revision that won, keeping its change.
func TestPublisher_ConcurrentPublishKeepsBoth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()
	store := newMemStore()
	sales, hr := uuid.New(), uuid.New()
	store.policies[sales], store.policies[hr] = publishedPolicies(sales), publishedPolicies(hr)
	p := newPublisher(t, store, &memObjects{}, &now)
	store.raceOnce = func() {
		if _, err := p.PublishCatalog(ctx, hr, []string{"hr"}, ViewInspection{}, uuid.New()); err != nil {
			t.Errorf("racing publish: %v", err)
		}
	}
	rev, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	if c := contentOf(t, rev); len(c.Catalogs) != 2 {
		t.Fatalf("catalogs = %v, want both publishes", c.Catalogs)
	}
}

// TestPublisher_RetryReadsTheCatalogAgain: a publish that loses the race to
// a publish of the same catalog writes the catalog as it is now, never the
// snapshot it read before the race.
func TestPublisher_RetryReadsTheCatalogAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()
	store := newMemStore()
	sales := uuid.New()
	store.policies[sales] = publishedPolicies(sales)
	p := newPublisher(t, store, &memObjects{}, &now)
	store.raceOnce = func() {
		store.policies[sales][0].Compiled = "region = 'US'"
		if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New()); err != nil {
			t.Errorf("racing publish: %v", err)
		}
	}
	rev, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	rows := contentOf(t, rev).Catalogs[sales.String()].Tables["sales"]["orders"].RowPolicies
	if len(rows) != 1 || rows[0].Using != "region = 'US'" {
		t.Fatalf("row policies = %+v, want the edit the racing publish carried", rows)
	}
}

func TestPublisher_RollbackRetryResolvesNamesAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()
	store := newMemStore()
	sales := uuid.New()
	store.policies[sales] = publishedPolicies(sales)
	p := newPublisher(t, store, &memObjects{}, &now)
	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	name := "lake"
	names := func(context.Context, uuid.UUID) ([]string, error) { return []string{name}, nil }
	store.raceOnce = func() {
		name = "lake_v2"
		if _, err := p.PublishCatalog(ctx, sales, []string{name}, ViewInspection{}, uuid.New()); err != nil {
			t.Errorf("racing publish: %v", err)
		}
	}
	back, err := p.Rollback(ctx, first.ID, ViewInspection{}, uuid.New(), names)
	if err != nil {
		t.Fatal(err)
	}
	if got := contentOf(t, back).Catalogs[sales.String()].Names; !slices.Equal(got, []string{"lake_v2"}) {
		t.Fatalf("restored names = %v, want the name the binding took during the retry", got)
	}
}

func TestPublisher_PublishInitial(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("nothing published", func(t *testing.T) {
		t.Parallel()
		store, objects := newMemStore(), &memObjects{}
		user := uuid.New()
		store.subjects = []SubjectSource{{UserID: db.UUID{Bytes: user, Valid: true}, Email: "a@x.io"}}
		p := newPublisher(t, store, objects, &now)
		rev, published, err := p.PublishInitial(ctx)
		if err != nil || !published {
			t.Fatalf("PublishInitial = %v, %v", published, err)
		}
		content := contentOf(t, rev)
		if rev.Reason != ReasonPublish || rev.CreatedBy != nil || rev.SourceID != nil || len(content.Catalogs) != 0 {
			t.Fatalf("initial revision = %+v, content %+v", rev, content)
		}
		if len(content.Subjects) == 0 {
			t.Fatal("the initial revision carries no subjects")
		}
		if !rev.NotAfter.Equal(now.Add(24 * time.Hour)) {
			t.Fatalf("lease ends %s, want %s", rev.NotAfter, now.Add(24*time.Hour))
		}
		if _, ok := objects.objects[BundleKey(rev.ID)]; !ok {
			t.Fatal("the initial bundle was not stored")
		}
	})

	t.Run("a revision is already published", func(t *testing.T) {
		t.Parallel()
		store, objects := newMemStore(), &memObjects{}
		p := newPublisher(t, store, objects, &now)
		sales := uuid.New()
		store.policies[sales] = publishedPolicies(sales)
		first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
		if err != nil {
			t.Fatal(err)
		}
		if _, published, err := p.PublishInitial(ctx); err != nil || published {
			t.Fatalf("PublishInitial over a published revision = %v, %v", published, err)
		}
		if got, _ := store.PublishedRevision(ctx); got.ID != first.ID {
			t.Fatalf("published revision = %s, want %s", got.ID, first.ID)
		}
	})

	t.Run("another replica publishes first", func(t *testing.T) {
		t.Parallel()
		store, objects := newMemStore(), &memObjects{}
		p := newPublisher(t, store, objects, &now)
		other := newPublisher(t, store, objects, &now)
		var winner Revision
		store.raceOnce = func() {
			rev, published, err := other.PublishInitial(ctx)
			if err != nil || !published {
				t.Errorf("the other replica's PublishInitial = %v, %v", published, err)
			}
			winner = rev
		}
		if _, published, err := p.PublishInitial(ctx); err != nil || published {
			t.Fatalf("PublishInitial that lost the race = %v, %v, want false and no error", published, err)
		}
		if got, _ := store.PublishedRevision(ctx); got.ID != winner.ID {
			t.Fatalf("published revision = %s, want the winner %s", got.ID, winner.ID)
		}
	})

	t.Run("the bundle cannot be stored", func(t *testing.T) {
		t.Parallel()
		store, objects := newMemStore(), &memObjects{fail: errors.New("storage down")}
		p := newPublisher(t, store, objects, &now)
		if _, published, err := p.PublishInitial(ctx); err == nil || published {
			t.Fatalf("PublishInitial with storage down = %v, %v, want an error", published, err)
		}
		if _, err := store.PublishedRevision(ctx); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a pointer was published without its bundle: %v", err)
		}
	})
}

func TestPublisher_ReissueAndRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)

	initial, changed, err := p.Reissue(ctx)
	if err != nil || !changed || initial.Reason != ReasonPublish || len(contentOf(t, initial).Catalogs) != 0 {
		t.Fatalf("Reissue with nothing published = %+v, %v, %v, want the initial revision", initial, changed, err)
	}
	sales := uuid.New()
	store.policies[sales] = publishedPolicies(sales)
	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatal(err)
	}

	now = now.Add(11 * time.Hour)
	if _, changed, err := p.Reissue(ctx); err != nil || changed {
		t.Fatalf("Reissue with most of the lease left = %v, %v", changed, err)
	}

	store.subjects = []SubjectSource{{UserID: db.UUID{Bytes: uuid.New(), Valid: true}, Email: "new@x.io"}}
	bySubjects, changed, err := p.Reissue(ctx)
	if err != nil || !changed || bySubjects.Reason != ReasonSubjects || *bySubjects.SourceID != first.ID {
		t.Fatalf("Reissue after a subject change = %+v, %v, %v", bySubjects, changed, err)
	}

	now = now.Add(13 * time.Hour)
	byLease, changed, err := p.Reissue(ctx)
	if err != nil || !changed || byLease.Reason != ReasonReissue || !byLease.NotAfter.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("Reissue past half the lease = %+v, %v, %v", byLease, changed, err)
	}

	// Rollback re-issues the first revision's policies after they changed.
	store.policies[sales] = nil
	emptied, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil || len(contentOf(t, emptied).Catalogs) != 0 {
		t.Fatalf("emptying = %v", err)
	}
	renamed := func(context.Context, uuid.UUID) ([]string, error) { return []string{"lake_v2", "lake_v2"}, nil }
	back, err := p.Rollback(ctx, first.ID, ViewInspection{}, uuid.New(), renamed)
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	c := contentOf(t, back)
	if back.Reason != ReasonRollback || *back.SourceID != first.ID || len(c.Catalogs) != 1 || len(c.Subjects) != 1 {
		t.Fatalf("rollback = %+v, content %+v", back, c)
	}
	if got := c.Catalogs[sales.String()].Names; !slices.Equal(got, []string{"lake_v2"}) {
		t.Fatalf("restored names = %v, want the catalog's names today", got)
	}
	if _, err := p.Rollback(ctx, uuid.New(), ViewInspection{}, uuid.New(), renamed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Rollback to an unknown revision: %v", err)
	}

	// A catalog that cannot carry policies today refuses the rollback; one
	// that is gone leaves the bundle.
	unenforced := errors.New("unenforced binding")
	refusing := func(context.Context, uuid.UUID) ([]string, error) { return nil, unenforced }
	if _, err := p.Rollback(ctx, first.ID, ViewInspection{}, uuid.New(), refusing); !errors.Is(err, unenforced) {
		t.Fatalf("Rollback over an unenforced binding: %v", err)
	}
	gone := func(context.Context, uuid.UUID) ([]string, error) { return nil, nil }
	dropped, err := p.Rollback(ctx, first.ID, ViewInspection{}, uuid.New(), gone)
	if err != nil || len(contentOf(t, dropped).Catalogs) != 0 {
		t.Fatalf("Rollback of a deleted catalog = %v, %v", contentOf(t, dropped).Catalogs, err)
	}
}

func TestPublisher_CatalogChanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()
	store := newMemStore()
	sales := uuid.New()
	store.policies[sales] = publishedPolicies(sales)
	p := newPublisher(t, store, &memObjects{}, &now)
	if changed, err := p.CatalogChanged(ctx, sales, []string{"lake"}); err != nil || !changed {
		t.Fatalf("before publishing = %v, %v", changed, err)
	}
	if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if changed, err := p.CatalogChanged(ctx, sales, []string{"lake"}); err != nil || changed {
		t.Fatalf("after publishing = %v, %v", changed, err)
	}
	if changed, err := p.CatalogChanged(ctx, sales, []string{"lake_v2"}); err != nil || !changed {
		t.Fatalf("after a binding rename = %v, %v", changed, err)
	}
	store.policies[sales][0].Compiled = "region = 'US'"
	if changed, err := p.CatalogChanged(ctx, sales, []string{"lake"}); err != nil || !changed {
		t.Fatalf("after an edit = %v, %v", changed, err)
	}
}

// TestPublisher_PublishRego: a catalog with a valid hosted Rego publishes it
// in a format_version 2 bundle, replaces its form policies, and an invalid Rego
// cannot be published (ADR 0034).
func TestPublisher_PublishRego(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.policies[sales] = publishedPolicies(sales)
	store.regos[sales] = RegoDraft{
		CatalogID: sales, Package: "catalogs.lake", Policy: "package catalogs.lake\n", Tests: "package catalogs.lake\n",
		Validation: ValidationValid, RegoAllow: true,
	}
	rev, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatalf("publish Rego: %v", err)
	}
	content := contentOf(t, rev)
	catalog := content.Catalogs[sales.String()]
	if catalog.Rego == nil || catalog.Rego.Package != "catalogs.lake" || len(catalog.Tables) != 0 || len(catalog.Names) != 1 {
		t.Fatalf("catalog content = %+v, want only the Rego", catalog)
	}
	files := untar(t, objects.objects[BundleKey(rev.ID)])
	if _, ok := files["catalogs/lake.rego"]; !ok {
		t.Fatalf("bundle files = %v, want catalogs/lake.rego", slices.Sorted(maps.Keys(files)))
	}
	var data bundleData
	if err := json.Unmarshal(files[DataRoot+"/data.json"], &data); err != nil {
		t.Fatal(err)
	}
	if data.FormatVersion != FormatVersionRego || data.Rego["lake"].Suffix != "lake" || !data.Rego["lake"].Allow {
		t.Fatalf("bundle data = %+v, want format 2 and the Rego catalog", data)
	}

	store.regos[sales] = RegoDraft{CatalogID: sales, Package: "catalogs.lake", Policy: "package catalogs.lake\n", Validation: ValidationInvalid,
		Errors: []RegoError{{Line: 1, Message: "syntax error"}}}
	store.policies[sales] = nil // no form policies to fall back to
	_, err = p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	var refused *RefusedError
	if !errors.As(err, &refused) || len(refused.Problems) != 1 || refused.Problems[0].Code != ProblemRegoInvalid {
		t.Fatalf("invalid Rego publish = %v, want ProblemRegoInvalid", err)
	}
}

// TestPublisher_PublishTags: a Rego catalog's publish carries the current
// column tags in the revision content, keyed by the engine catalog name, and
// the bundle's tags/data.json holds them (ADR 0033).
func TestPublisher_PublishTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.regos[sales] = RegoDraft{CatalogID: sales, Package: "catalogs.lake", Policy: "package catalogs.lake\n", Tests: "package catalogs.lake\n", Validation: ValidationValid, RegoAllow: true}
	store.tags = map[string]map[string]map[string]map[string][]string{
		sales.String(): {"sales": {"orders": {"email": {"pii"}}}},
	}
	rev, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatalf("publish Rego: %v", err)
	}
	content := contentOf(t, rev)
	if tags := content.Tags["lake"]["sales"]["orders"]["email"]; !slices.Equal(tags, []string{"pii"}) {
		t.Fatalf("content.Tags = %+v, want lake.sales.orders.email = [pii]", content.Tags)
	}
	files := untar(t, objects.objects[BundleKey(rev.ID)])
	var tagsData map[string]any
	if err := json.Unmarshal(files[TagsRoot+"/data.json"], &tagsData); err != nil {
		t.Fatalf("tags/data.json: %v", err)
	}
	if got := tagsData["lake"].(map[string]any)["sales"].(map[string]any)["orders"].(map[string]any)["email"].([]any); !slices.Equal(anyStrings(got), []string{"pii"}) {
		t.Fatalf("tags/data.json = %v, want lake.sales.orders.email = [pii]", tagsData)
	}
}

func anyStrings(in []any) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = v.(string)
	}
	return out
}

// TestPublisher_TagMaskReissueOnNewColumnOrTag: a mask by tag is expanded when
// a revision is built, and a metadata sync that adds a column or a tag builds
// a new revision with the tags reason, without a publish (ADR 0033).
func TestPublisher_TagMaskReissueOnNewColumnOrTag(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	tagMask := func(name, tag string, priority int32, template MaskTemplate, constant string) Policy {
		return Policy{
			ID: uuid.New(), Name: name, Kind: KindTagMask,
			Target: Target{CatalogID: sales, Tag: tag}, Priority: priority,
			Subjects: []Subject{{Everyone: true}}, Template: template, ConstantValue: constant,
			Validation: ValidationValid, State: StateEnabled,
		}
	}
	store.policies[sales] = []Policy{
		tagMask("mask-pii", "pii", 5, MaskTemplateConstant, "***"),
		tagMask("hide-untagged", "", 10, MaskTemplateNull, ""),
	}
	store.columns = map[string]CatalogColumns{
		sales.String(): {"sales": {
			"orders": {
				"email":  {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"},
				"amount": {Tags: nil, TypeSystem: "iceberg", NativeType: "long"},
				"note":   {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
			},
			"customers": {
				"name": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
			},
		}},
	}
	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	content := contentOf(t, first)
	orders := content.Catalogs[sales.String()].Tables["sales"]["orders"]
	if orders == nil {
		t.Fatalf("published tables = %+v", content.Catalogs[sales.String()].Tables)
	}
	if m := orders.ColumnMasks["email"]; len(m) != 1 || m[0].Name != "mask-pii" || m[0].Expression != "'***'" {
		t.Fatalf("email masks = %+v, want the tag mask", m)
	}
	if m := orders.ColumnMasks["amount"]; len(m) != 1 || m[0].Name != "hide-untagged" || m[0].Expression != "NULL" {
		t.Fatalf("amount masks = %+v, want the no-tags mask with NULL for a numeric column", m)
	}
	if m := content.Catalogs[sales.String()].Tables["sales"]["customers"].ColumnMasks["name"]; len(m) != 1 || m[0].Name != "hide-untagged" {
		t.Fatalf("customers.name masks = %+v", m)
	}
	// The bundle carries only the expanded column masks, not the tag masks:
	// its format is unchanged.
	files := untar(t, objects.objects[BundleKey(first.ID)])
	dataJSON := string(files[DataRoot+"/data.json"])
	if strings.Contains(dataJSON, "tag_masks") || !strings.Contains(dataJSON, `"mask-pii"`) {
		t.Fatalf("bundle data = %s, want expanded masks and no tag_masks", dataJSON)
	}
	if _, changed, err := p.Reissue(ctx); err != nil || changed {
		t.Fatalf("Reissue with no change = %v, %v", changed, err)
	}

	// A new column that carries the tag is masked by the next re-issue.
	store.columns[sales.String()]["sales"]["orders"]["phone"] = Column{
		Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string",
	}
	byColumn, changed, err := p.Reissue(ctx)
	if err != nil || !changed || byColumn.Reason != ReasonTags || *byColumn.SourceID != first.ID {
		t.Fatalf("Reissue after a new column = %+v, %v, %v, want a new ReasonTags revision", byColumn, changed, err)
	}
	if m := contentOf(t, byColumn).Catalogs[sales.String()].Tables["sales"]["orders"].ColumnMasks["phone"]; len(m) != 1 || m[0].Name != "mask-pii" {
		t.Fatalf("phone masks = %+v, want the pii tag mask", m)
	}

	// Tagging an existing column changes which mask applies to it.
	store.columns[sales.String()]["sales"]["orders"]["note"] = Column{
		Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string",
	}
	byTag, changed, err := p.Reissue(ctx)
	if err != nil || !changed || byTag.Reason != ReasonTags {
		t.Fatalf("Reissue after a tag change = %+v, %v, %v", byTag, changed, err)
	}
	if m := contentOf(t, byTag).Catalogs[sales.String()].Tables["sales"]["orders"].ColumnMasks["note"]; len(m) != 1 || m[0].Name != "mask-pii" {
		t.Fatalf("note masks = %+v, want the pii tag mask", m)
	}
	if _, changed, err := p.Reissue(ctx); err != nil || changed {
		t.Fatalf("Reissue after the sync settled = %v, %v", changed, err)
	}
}

// TestPublisher_RollbackReexpandsTagMasks: rolling back to a revision with a
// mask by tag restores the mask by tag and expands it against the columns of
// today, not the columns of the revision it rolls back to (ADR 0033).
func TestPublisher_RollbackReexpandsTagMasks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.columns = map[string]CatalogColumns{sales.String(): {"s": {"t": {
		"email": {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"},
	}}}}
	store.policies[sales] = []Policy{{
		ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
		Target: Target{CatalogID: sales, Tag: "pii"}, Priority: 1,
		Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
		Validation: ValidationValid, State: StateEnabled,
	}}
	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	// A row filter is added and published, and a new tagged column appears.
	store.columns[sales.String()]["s"]["t"]["phone"] = Column{
		Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string",
	}
	store.policies[sales] = append(store.policies[sales], Policy{
		ID: uuid.New(), Name: "br", Kind: KindRowFilter,
		Target: Target{CatalogID: sales, Schema: "s", Table: "t"}, Mode: ModePermissive,
		Subjects: []Subject{{Everyone: true}}, Expression: "region = 'BR'", Compiled: "region = 'BR'",
		Validation: ValidationValid, State: StateEnabled,
	})
	second, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatalf("second publish: %v", err)
	}
	if second.ID == first.ID {
		t.Fatal("the second publish did not create a revision")
	}
	names := func(context.Context, uuid.UUID) ([]string, error) { return []string{"lake"}, nil }
	back, err := p.Rollback(ctx, first.ID, ViewInspection{}, uuid.New(), names)
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	restored := contentOf(t, back).Catalogs[sales.String()]
	if len(restored.Tables["s"]["t"].RowPolicies) != 0 {
		t.Fatalf("rollback kept the row filter added later: %+v", restored.Tables["s"]["t"].RowPolicies)
	}
	if m := restored.Tables["s"]["t"].ColumnMasks["phone"]; len(m) != 1 || m[0].Name != "mask-pii" {
		t.Fatalf("phone masks after rollback = %+v, want the mask by tag expanded for today's columns", m)
	}
	_, to, _, err := p.RollbackPreview(ctx, first.ID, names)
	if err != nil {
		t.Fatalf("rollback preview: %v", err)
	}
	if _, hasPhone := to[sales.String()].Tables["s"]["t"].ColumnMasks["phone"]; !hasPhone {
		t.Fatalf("rollback preview = %+v, want the mask by tag expanded for today's columns", to)
	}
}

// TestPublisher_ReissueRefusesTrustedDefinerView: a re-issue that expands a
// mask by tag onto a new table judges the SECURITY DEFINER views, as a publish
// does, and refuses while a trusted-owned view reads a policied table (ADR
// 0028, ADR 0033).
func TestPublisher_ReissueRefusesTrustedDefinerView(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.columns = map[string]CatalogColumns{sales.String(): {"sales": {"orders": {
		"email": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
	}}}}
	store.policies[sales] = []Policy{{
		ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
		Target: Target{CatalogID: sales, Tag: "pii"}, Priority: 1,
		Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
		Validation: ValidationValid, State: StateEnabled,
	}}
	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	// A column is tagged: the next re-issue puts the table under policy.
	store.columns[sales.String()]["sales"]["orders"]["email"] = Column{
		Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string",
	}
	views := ViewInspection{Views: []CatalogView{{
		Catalogs: []string{"lake"},
		View:     connections.View{Namespace: connections.Namespace{"sales"}, Name: "v_orders", Owner: "baleia_admin", SQL: "SELECT * FROM orders"},
		Reads:    []TableName{NewTableName("lake", "sales", "orders")},
	}}}
	p.Views = func(context.Context) (ViewInspection, error) { return views, nil }
	var refused *RefusedError
	if _, _, err := p.Reissue(ctx); !errors.As(err, &refused) {
		t.Fatalf("Reissue over a trusted DEFINER view = %v, want a RefusedError", err)
	}
	if len(refused.Problems) != 1 || refused.Problems[0].Code != ProblemTrustedDefiner {
		t.Fatalf("problems = %+v, want trusted_definer_view", refused.Problems)
	}
	published, err := store.PublishedRevision(ctx)
	if err != nil || published.ID != first.ID {
		t.Fatalf("published revision = %+v, %v; want the first revision kept", published, err)
	}
	// Without the view the re-issue publishes the expanded mask.
	p.Views = func(context.Context) (ViewInspection, error) { return ViewInspection{}, nil }
	rev, changed, err := p.Reissue(ctx)
	if err != nil || !changed || rev.Reason != ReasonTags {
		t.Fatalf("Reissue after the view is gone = %+v, %v, %v", rev, changed, err)
	}
	if m := contentOf(t, rev).Catalogs[sales.String()].Tables["sales"]["orders"].ColumnMasks["email"]; len(m) != 1 || m[0].Name != "mask-pii" {
		t.Fatalf("email masks = %+v, want the tag mask", m)
	}
}

// TestPublisher_ReissueRefusesCoverageKeepsSubjectsAndLease: when a view
// refuses a new mask coverage, the previous expansion stays and the subjects
// and lease are still published; the refusal is reported separately so a
// revoked user is not kept authorized and the lease does not lapse.
func TestPublisher_ReissueRefusesCoverageKeepsSubjectsAndLease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.columns = map[string]CatalogColumns{sales.String(): {"sales": {"orders": {
		"email": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
	}}}}
	store.policies[sales] = []Policy{{
		ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
		Target: Target{CatalogID: sales, Tag: "pii"}, Priority: 1,
		Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
		Validation: ValidationValid, State: StateEnabled,
	}}
	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	// The column is tagged, a trusted view reads the table, and subjects change.
	store.columns[sales.String()]["sales"]["orders"]["email"] = Column{
		Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string",
	}
	p.Views = func(context.Context) (ViewInspection, error) {
		return ViewInspection{Views: []CatalogView{{
			Catalogs: []string{"lake"},
			View:     connections.View{Namespace: connections.Namespace{"sales"}, Name: "v_orders", Owner: "baleia_admin", SQL: "SELECT * FROM orders"},
			Reads:    []TableName{NewTableName("lake", "sales", "orders")},
		}}}, nil
	}
	store.subjects = []SubjectSource{{UserID: db.UUID{Bytes: uuid.New(), Valid: true}, Email: "new@x.io"}}
	rev, changed, err := p.Reissue(ctx)
	var refused *RefusedError
	if !changed || !errors.As(err, &refused) {
		t.Fatalf("Reissue = %+v, changed %v, err %v; want a published revision and a RefusedError", rev, changed, err)
	}
	if rev.Reason != ReasonSubjects || rev.ID == first.ID {
		t.Fatalf("revision = %+v, want a new subjects revision", rev)
	}
	got := contentOf(t, rev)
	if len(got.Subjects) != 1 {
		t.Fatalf("subjects = %+v, want the updated subject map", got.Subjects)
	}
	if len(got.Catalogs[sales.String()].Tables) != 0 {
		t.Fatalf("tables = %+v, want the previous expansion kept", got.Catalogs[sales.String()].Tables)
	}
	// A later pass with nothing else to publish does not store a revision, but
	// still reports the refusal.
	again, changed, err := p.Reissue(ctx)
	if changed || again.ID != rev.ID || !errors.As(err, &refused) {
		t.Fatalf("second Reissue = %+v, changed %v, err %v; want the same revision and a refusal", again, changed, err)
	}
}

// TestPublisher_ReissueRefusalRevertsOnlyNewTables: when a view refuses a new
// coverage, only the tables it newly policies are reverted; a new mask on an
// already-policied table is still published.
func TestPublisher_ReissueRefusalRevertsOnlyNewTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.columns = map[string]CatalogColumns{sales.String(): {"sales": {
		"orders":    {"email": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"}},
		"customers": {"phone": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"}},
	}}}
	store.policies[sales] = []Policy{
		{
			ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
			Target: Target{CatalogID: sales, Tag: "pii"}, Priority: 1,
			Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
			Validation: ValidationValid, State: StateEnabled,
		},
		{
			ID: uuid.New(), Name: "br", Kind: KindRowFilter,
			Target: Target{CatalogID: sales, Schema: "sales", Table: "orders"}, Mode: ModePermissive,
			Subjects: []Subject{{Everyone: true}}, Expression: "region = 'BR'", Compiled: "region = 'BR'",
			Validation: ValidationValid, State: StateEnabled,
		},
	}
	if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New()); err != nil {
		t.Fatalf("publish: %v", err)
	}
	p.Views = func(context.Context) (ViewInspection, error) {
		return ViewInspection{Views: []CatalogView{{
			Catalogs: []string{"lake"},
			View:     connections.View{Namespace: connections.Namespace{"sales"}, Name: "v_customers", Owner: "baleia_admin", SQL: "SELECT * FROM customers"},
			Reads:    []TableName{NewTableName("lake", "sales", "customers")},
		}}}, nil
	}
	store.columns[sales.String()]["sales"]["orders"]["email"] = Column{Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"}
	store.columns[sales.String()]["sales"]["customers"]["phone"] = Column{Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"}
	rev, changed, err := p.Reissue(ctx)
	var refused *RefusedError
	if !changed || !errors.As(err, &refused) || rev.Reason != ReasonTags {
		t.Fatalf("Reissue = %+v, changed %v, err %v; want a tags revision and a RefusedError", rev, changed, err)
	}
	tables := contentOf(t, rev).Catalogs[sales.String()].Tables
	if m := tables["sales"]["orders"].ColumnMasks["email"]; len(m) != 1 || m[0].Name != "mask-pii" {
		t.Fatalf("orders.email masks = %+v, want the new tag mask kept", m)
	}
	if _, exists := tables["sales"]["customers"]; exists {
		t.Fatalf("customers = %+v, want the newly policied table reverted", tables["sales"]["customers"])
	}
}

// TestPublisher_ReissueRevertsOnlyBlockedTables: when a view blocks one
// newly-policied table, the other newly-policied tables (even in another
// catalog) keep their new masks, and only the blocked table keeps its previous
// expansion.
func TestPublisher_ReissueRevertsOnlyBlockedTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales, hr := uuid.New(), uuid.New()
	store.columns = map[string]CatalogColumns{
		sales.String(): {"sales": {"orders": {
			"email": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
		}}},
		hr.String(): {"public": {"employees": {
			"email": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
		}}},
	}
	tagMask := func(catalog uuid.UUID) Policy {
		return Policy{
			ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
			Target: Target{CatalogID: catalog, Tag: "pii"}, Priority: 1,
			Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
			Validation: ValidationValid, State: StateEnabled,
		}
	}
	store.policies[sales] = []Policy{tagMask(sales)}
	store.policies[hr] = []Policy{tagMask(hr)}
	if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New()); err != nil {
		t.Fatalf("publish sales: %v", err)
	}
	if _, err := p.PublishCatalog(ctx, hr, []string{"hr"}, ViewInspection{}, uuid.New()); err != nil {
		t.Fatalf("publish hr: %v", err)
	}
	p.Views = func(context.Context) (ViewInspection, error) {
		return ViewInspection{Views: []CatalogView{{
			Catalogs: []string{"lake"},
			View:     connections.View{Namespace: connections.Namespace{"sales"}, Name: "v_orders", Owner: "baleia_admin", SQL: "SELECT * FROM orders"},
			Reads:    []TableName{NewTableName("lake", "sales", "orders")},
		}}}, nil
	}
	store.columns[sales.String()]["sales"]["orders"]["email"] = Column{Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"}
	store.columns[hr.String()]["public"]["employees"]["email"] = Column{Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"}
	rev, changed, err := p.Reissue(ctx)
	var refused *RefusedError
	if !changed || !errors.As(err, &refused) || rev.Reason != ReasonTags {
		t.Fatalf("Reissue = %+v, changed %v, err %v; want a tags revision and a RefusedError", rev, changed, err)
	}
	got := contentOf(t, rev).Catalogs
	if _, exists := got[sales.String()].Tables["sales"]["orders"]; exists {
		t.Fatalf("blocked sales table = %+v, want the previous expansion kept", got[sales.String()].Tables)
	}
	if m := got[hr.String()].Tables["public"]["employees"].ColumnMasks["email"]; len(m) != 1 || m[0].Name != "mask-pii" {
		t.Fatalf("hr masks = %+v, want the new mask kept in the unblocked catalog", m)
	}
}

// TestPublisher_PublishScopesTagMaskRefresh: publishing one catalog does not
// re-expand the masks by tag of other catalogs, so their metadata changes are
// not stored unreviewed and their views cannot block the publish.
func TestPublisher_PublishScopesTagMaskRefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales, hr := uuid.New(), uuid.New()
	store.columns = map[string]CatalogColumns{
		sales.String(): {"sales": {"orders": {
			"email": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
		}}},
		hr.String(): {"public": {"employees": {
			"email": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
		}}},
	}
	tagMask := func(catalog uuid.UUID) Policy {
		return Policy{
			ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
			Target: Target{CatalogID: catalog, Tag: "pii"}, Priority: 1,
			Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
			Validation: ValidationValid, State: StateEnabled,
		}
	}
	store.policies[sales] = []Policy{tagMask(sales)}
	store.policies[hr] = []Policy{tagMask(hr)}
	if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New()); err != nil {
		t.Fatalf("publish sales: %v", err)
	}
	if _, err := p.PublishCatalog(ctx, hr, []string{"hr"}, ViewInspection{}, uuid.New()); err != nil {
		t.Fatalf("publish hr: %v", err)
	}
	// A column in hr becomes tagged and a trusted view reads its table.
	store.columns[hr.String()]["public"]["employees"]["email"] = Column{Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"}
	views := ViewInspection{Views: []CatalogView{{
		Catalogs: []string{"hr"},
		View:     connections.View{Namespace: connections.Namespace{"public"}, Name: "v_employees", Owner: "baleia_admin", SQL: "SELECT * FROM employees"},
		Reads:    []TableName{NewTableName("hr", "public", "employees")},
	}}}
	rev, err := p.PublishCatalog(ctx, sales, []string{"lake"}, views, uuid.New())
	if err != nil {
		t.Fatalf("publish sales with an unrelated view = %v", err)
	}
	if tables := contentOf(t, rev).Catalogs[hr.String()].Tables; len(tables) != 0 {
		t.Fatalf("hr tables = %+v, want hr left as the published revision had it", tables)
	}
}

// TestPublisher_ReissueViewCheckScopesToNewTables: a trusted view over a table
// that was already policied does not block a re-issue that newly policies
// another table.
func TestPublisher_ReissueViewCheckScopesToNewTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.columns = map[string]CatalogColumns{sales.String(): {"sales": {
		"orders":    {"email": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"}},
		"customers": {"phone": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"}},
	}}}
	store.policies[sales] = []Policy{
		{
			ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
			Target: Target{CatalogID: sales, Tag: "pii"}, Priority: 1,
			Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
			Validation: ValidationValid, State: StateEnabled,
		},
		{
			ID: uuid.New(), Name: "br", Kind: KindRowFilter,
			Target: Target{CatalogID: sales, Schema: "sales", Table: "orders"}, Mode: ModePermissive,
			Subjects: []Subject{{Everyone: true}}, Expression: "region = 'BR'", Compiled: "region = 'BR'",
			Validation: ValidationValid, State: StateEnabled,
		},
	}
	if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New()); err != nil {
		t.Fatalf("publish: %v", err)
	}
	// The view over orders appears after publication; customers gets a tag.
	p.Views = func(context.Context) (ViewInspection, error) {
		return ViewInspection{Views: []CatalogView{{
			Catalogs: []string{"lake"},
			View:     connections.View{Namespace: connections.Namespace{"sales"}, Name: "v_orders", Owner: "baleia_admin", SQL: "SELECT * FROM orders"},
			Reads:    []TableName{NewTableName("lake", "sales", "orders")},
		}}}, nil
	}
	store.columns[sales.String()]["sales"]["customers"]["phone"] = Column{
		Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string",
	}
	rev, changed, err := p.Reissue(ctx)
	if err != nil || !changed || rev.Reason != ReasonTags {
		t.Fatalf("Reissue = %+v, %v, %v; want a tags revision", rev, changed, err)
	}
	if m := contentOf(t, rev).Catalogs[sales.String()].Tables["sales"]["customers"].ColumnMasks["phone"]; len(m) != 1 || m[0].Name != "mask-pii" {
		t.Fatalf("customers.phone masks = %+v, want the tag mask", m)
	}
}

// TestPublisher_ReissueSkipsViewCheckOnRemovalOnly: removing a mask by tag
// must not let a view created after publication block the lease renewal; only
// a re-issue that adds a new policied table judges the views.
func TestPublisher_ReissueSkipsViewCheckOnRemovalOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.columns = map[string]CatalogColumns{sales.String(): {"sales": {"orders": {
		"email": {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"},
	}}}}
	store.policies[sales] = []Policy{{
		ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
		Target: Target{CatalogID: sales, Tag: "pii"}, Priority: 1,
		Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
		Validation: ValidationValid, State: StateEnabled,
	}}
	if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New()); err != nil {
		t.Fatalf("publish: %v", err)
	}
	// A trusted view appears later, and the tag is removed from the column.
	p.Views = func(context.Context) (ViewInspection, error) {
		return ViewInspection{Views: []CatalogView{{
			Catalogs: []string{"lake"},
			View:     connections.View{Namespace: connections.Namespace{"sales"}, Name: "v_orders", Owner: "baleia_admin", SQL: "SELECT * FROM orders"},
			Reads:    []TableName{NewTableName("lake", "sales", "orders")},
		}}}, nil
	}
	store.columns[sales.String()]["sales"]["orders"]["email"] = Column{Tags: nil, TypeSystem: "iceberg", NativeType: "string"}
	rev, changed, err := p.Reissue(ctx)
	if err != nil || !changed || rev.Reason != ReasonTags {
		t.Fatalf("Reissue after removing the tag = %+v, %v, %v, want a new tags revision", rev, changed, err)
	}
	if len(contentOf(t, rev).Catalogs[sales.String()].Tables) != 0 {
		t.Fatalf("tables = %+v, want no masks after the tag was removed", contentOf(t, rev).Catalogs[sales.String()].Tables)
	}
}

// TestPublisher_ReviewedExpansionMustMatchStored: a metadata change between
// the read the review was computed from and the final expansion makes the
// review stale instead of storing an expansion nobody reviewed, for publish
// and for rollback.
func TestPublisher_ReviewedExpansionMustMatchStored(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.columns = map[string]CatalogColumns{sales.String(): {"sales": {"orders": {
		"email": {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"},
	}}}}
	store.policies[sales] = []Policy{{
		ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
		Target: Target{CatalogID: sales, Tag: "pii"}, Priority: 1,
		Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
		Validation: ValidationValid, State: StateEnabled,
	}}
	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	// The change is reviewed with only email tagged.
	edited := store.policies[sales][0]
	edited.Template = MaskTemplateConstant
	edited.ConstantValue = "***"
	store.policies[sales] = []Policy{edited}
	after, _, err := p.CatalogAfter(ctx, sales, []string{"lake"})
	if err != nil {
		t.Fatalf("CatalogAfter: %v", err)
	}
	review := CatalogReview(sales, contentOf(t, first).Catalogs[sales.String()], after)
	// Between the read above and the final refresh, phone becomes tagged.
	calls := 0
	store.onListColumns = func(m *memStore) {
		calls++
		if calls == 2 {
			m.columns[sales.String()]["sales"]["orders"]["phone"] = Column{
				Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string",
			}
		}
	}
	if _, err := p.PublishCatalogReviewed(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New(), review); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("publish after a metadata change = %v, want ErrReviewStale", err)
	}
	published, err := store.PublishedRevision(ctx)
	if err != nil || published.ID != first.ID {
		t.Fatalf("published = %+v, %v; want the first revision kept", published, err)
	}

	// Rollback: the preview review is computed with only email tagged; the
	// refresh during the rollback sees phone and the rollback is stale.
	store.onListColumns = nil
	delete(store.columns[sales.String()]["sales"]["orders"], "phone")
	names := func(context.Context, uuid.UUID) ([]string, error) { return []string{"lake"}, nil }
	_, _, rollbackReview, err := p.RollbackPreview(ctx, first.ID, names)
	if err != nil {
		t.Fatalf("RollbackPreview: %v", err)
	}
	calls = 0
	store.onListColumns = func(m *memStore) {
		calls++
		if calls == 1 {
			m.columns[sales.String()]["sales"]["orders"]["phone"] = Column{
				Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string",
			}
		}
	}
	if _, err := p.RollbackReviewed(ctx, first.ID, ViewInspection{}, uuid.New(), names, rollbackReview); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("rollback after a metadata change = %v, want ErrReviewStale", err)
	}
}

// TestPublisher_CatalogChangedSeesTagMask: a tag mask that matches no column
// yet is still a draft to publish, so the catalog shows it as changed.
func TestPublisher_CatalogChangedSeesTagMask(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.columns = map[string]CatalogColumns{sales.String(): {"sales": {"orders": {
		"email": {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
	}}}}
	store.policies[sales] = []Policy{{
		ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
		Target: Target{CatalogID: sales, Tag: "pii"}, Priority: 1,
		Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateNull,
		Validation: ValidationValid, State: StateEnabled,
	}}
	if changed, err := p.CatalogChanged(ctx, sales, []string{"lake"}); err != nil || !changed {
		t.Fatalf("CatalogChanged with a draft tag mask = %v, %v, want true", changed, err)
	}
	if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New()); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if changed, err := p.CatalogChanged(ctx, sales, []string{"lake"}); err != nil || changed {
		t.Fatalf("CatalogChanged after publish = %v, %v, want false", changed, err)
	}
}

// TestPublisher_ReissueOnTagChange: a change of the columns' tags re-issues the
// published revision with the tags reason, even with most of the lease left.
func TestPublisher_ReissueOnTagChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.regos[sales] = RegoDraft{CatalogID: sales, Package: "catalogs.lake", Policy: "package catalogs.lake\n", Tests: "package catalogs.lake\n", Validation: ValidationValid, RegoAllow: true}
	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, uuid.New())
	if err != nil {
		t.Fatalf("publish Rego: %v", err)
	}
	if _, changed, err := p.Reissue(ctx); err != nil || changed {
		t.Fatalf("Reissue with no change = %v, %v", changed, err)
	}
	store.tags = map[string]map[string]map[string]map[string][]string{
		sales.String(): {"sales": {"orders": {"email": {"pii"}}}},
	}
	rev, changed, err := p.Reissue(ctx)
	if err != nil || !changed || rev.Reason != ReasonTags || *rev.SourceID != first.ID {
		t.Fatalf("Reissue after a tag change = %+v, %v, %v, want a new ReasonTags revision", rev, changed, err)
	}
	if tags := contentOf(t, rev).Tags["lake"]["sales"]["orders"]["email"]; !slices.Equal(tags, []string{"pii"}) {
		t.Fatalf("reissued tags = %+v, want [pii]", tags)
	}
}
