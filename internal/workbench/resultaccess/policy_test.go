package resultaccess_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
)

var catalogA, catalogB = uuid.MustParse("a0000000-0000-0000-0000-000000000000"), uuid.MustParse("b0000000-0000-0000-0000-000000000000")

// revision filters t in catalog a for everyone, by expr.
func revision(t *testing.T, expr string) datapolicy.Revision {
	t.Helper()
	return revisionOf(t, catalogA, expr)
}

func revisionOf(t *testing.T, catalog uuid.UUID, expr string) datapolicy.Revision {
	t.Helper()
	content := datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{}}
	if expr != "" {
		content.Catalogs[catalog.String()] = datapolicy.CatalogContent{
			Names: []string{"a"},
			Tables: map[string]map[string]*datapolicy.TablePolicies{"s": {"t": {RowPolicies: []datapolicy.RowPolicy{{
				Name: "p", Mode: datapolicy.ModePermissive, Using: expr, To: []datapolicy.Subject{{Everyone: true}},
			}}}}},
		}
	}
	raw, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	return datapolicy.Revision{ID: uuid.New(), Content: raw}
}

type policyStore struct {
	published, active datapolicy.Revision
	publishedErr      error
	statusErr         error
	engine            db.Engine
	engineErr         error
	targets           []db.ListWorkspaceTargetsRow
	bindings          []db.CatalogBinding
	disabled          db.UUID
	scopeErr          error
}

func (s policyStore) PublishedRevision(context.Context) (datapolicy.Revision, error) {
	return s.published, s.publishedErr
}

func (s policyStore) GetRevision(_ context.Context, id uuid.UUID) (datapolicy.Revision, error) {
	if id != s.active.ID {
		return datapolicy.Revision{}, datapolicy.ErrNotFound
	}
	return s.active, nil
}

func (s policyStore) EngineStatus(context.Context, uuid.UUID) (datapolicy.EngineStatus, error) {
	return datapolicy.EngineStatus{ActiveRevision: s.active.ID.String()}, s.statusErr
}

func (s policyStore) GetEngineByID(context.Context, db.UUID) (db.Engine, error) {
	return s.engine, s.engineErr
}

func (s policyStore) ListWorkspaceTargets(context.Context, db.UUID) ([]db.ListWorkspaceTargetsRow, error) {
	return s.targets, s.scopeErr
}

func (s policyStore) ListBindingsByEngine(context.Context, db.UUID) ([]db.CatalogBinding, error) {
	return s.bindings, s.scopeErr
}

func (s policyStore) GetCatalogByID(_ context.Context, id db.UUID) (db.Catalog, error) {
	return db.Catalog{ID: id, Enabled: id != s.disabled}, nil
}

func (s policyStore) policies() resultaccess.Policies {
	return resultaccess.Policies{Enabled: true, Revisions: s, Engines: s}
}

func identity(context.Context) (string, error) { return "u_1", nil }

func pg(id uuid.UUID) db.UUID { return db.UUID{Bytes: id, Valid: true} }

func TestRecordAndCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eu, us := revision(t, "region = 'EU'"), revision(t, "region = 'US'")
	enforcing := db.Engine{DataPolicies: true, Class: "federated"}
	base := policyStore{published: eu, active: eu, engine: enforcing}
	exec := db.QueryExecution{EngineID: pg(uuid.New()), TargetCatalogID: pg(catalogB)}

	run := resultaccess.Run{WorkspaceID: pg(uuid.New()), EngineID: exec.EngineID, CatalogID: exec.TargetCatalogID, Identity: "u_1"}
	recorded, err := base.policies().Record(ctx, run)
	if err != nil || recorded.Effect == nil || *recorded.Effect == "" || recorded.Scope != nil {
		t.Fatalf("Record = %v, %v", recorded, err)
	}
	// A run on catalog b still counts a's policies: queries join across them.
	if err := base.policies().Check(ctx, exec, recorded, identity); err != nil {
		t.Fatalf("Check of the same policies: %v", err)
	}

	for name, change := range map[string]func(s *policyStore){
		"published between the engine's revision and the run": func(s *policyStore) { s.published = us },
		"a policy the engine has not picked up":               func(s *policyStore) { s.active = revision(t, "") },
		"the engine never reported":                           func(s *policyStore) { s.statusErr = datapolicy.ErrNotFound },
		"a direct engine":                                     func(s *policyStore) { s.engine = db.Engine{Class: "direct"} },
	} {
		s := base
		change(&s)
		if got, _ := s.policies().Record(ctx, run); got.Effect != nil || got.Scope != nil {
			t.Errorf("%s: recorded %+v, want nothing", name, got)
		}
	}
	trusted := run
	trusted.Identity = ""
	if got, err := base.policies().Record(ctx, trusted); err != nil || got.Effect != nil || got.Scope != nil {
		t.Errorf("no user identity: recorded %+v, %v", got, err)
	}

	check := func(name string, s policyStore, rec resultaccess.Recorded, want error) {
		t.Helper()
		if err := s.policies().Check(ctx, exec, rec, identity); !errors.Is(err, want) {
			t.Errorf("%s: Check = %v, want %v", name, err, want)
		}
	}
	changed, removed, none, direct, gone := base, base, base, base, base
	changed.published = us
	removed.published = revision(t, "")
	none.publishedErr = datapolicy.ErrNotFound
	direct.engine = db.Engine{Class: "direct"}
	gone.engineErr = db.ErrNoRows
	check("changed", changed, recorded, resultaccess.ErrPolicyChanged)
	check("nothing recorded, with an effect", base, resultaccess.Recorded{}, resultaccess.ErrPolicyChanged)
	check("nothing recorded, without one", removed, resultaccess.Recorded{}, nil)
	check("policy removed", removed, recorded, nil)
	check("nothing published", none, resultaccess.Recorded{}, nil)
	// A direct engine reads its own catalog only.
	check("direct engine, policies elsewhere", direct, resultaccess.Recorded{}, nil)
	check("deleted engine", gone, resultaccess.Recorded{}, resultaccess.ErrPolicyChanged)

	off := changed.policies()
	off.Enabled = false
	if err := off.Check(ctx, exec, resultaccess.Recorded{}, identity); err != nil {
		t.Errorf("policies off: %v", err)
	}

	// What cannot be told is an error, never a yes.
	broken, unreadable, noEngine := base, base, base
	broken.publishedErr = errors.New("database down")
	unreadable.published.Content = []byte("{")
	noEngine.engineErr = errors.New("database down")
	for name, s := range map[string]policyStore{"published": broken, "content": unreadable, "engine": noEngine} {
		if err := s.policies().Check(ctx, exec, recorded, identity); err == nil || errors.Is(err, resultaccess.ErrPolicyChanged) {
			t.Errorf("%s unreadable: %v, want its error", name, err)
		}
	}
	failing := func(context.Context) (string, error) { return "", errors.New("user gone") }
	if err := base.policies().Check(ctx, exec, recorded, failing); err == nil {
		t.Error("identity unreadable: allowed")
	}
}

// scopeIDs is the catalogs a recorded scope lists.
func scopeIDs(t *testing.T, r resultaccess.Recorded) []string {
	t.Helper()
	if r.Effect != nil || r.Scope == nil {
		t.Fatalf("recorded %+v, want a scope and no effect", r)
	}
	var ids []string
	if err := json.Unmarshal(r.Scope, &ids); err != nil {
		t.Fatal(err)
	}
	return ids
}

// On an engine without data policies the rows are judged by the catalogs the
// run could reach, recorded when it ran.
func TestScopeOfAnEngineWithoutPolicies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engineID, target, joined, elsewhere := uuid.New(), uuid.New(), uuid.New(), catalogA
	row := func(id uuid.UUID) db.ListWorkspaceTargetsRow {
		return db.ListWorkspaceTargetsRow{EngineID: pg(engineID), CatalogID: pg(id), BindingEnabled: true, EngineEnabled: true, CatalogEnabled: true}
	}
	otherEngine, off := row(elsewhere), row(elsewhere)
	otherEngine.EngineID = pg(uuid.New())
	off.BindingEnabled = false
	sqe := policyStore{
		engine:  db.Engine{Kind: "sqe", Class: "federated", CatalogConnectionID: pg(uuid.New())},
		targets: []db.ListWorkspaceTargetsRow{row(joined), otherEngine, off},
		// Another catalog, not on the engine, has a policy.
		published: revision(t, "region = 'EU'"),
	}
	run := resultaccess.Run{WorkspaceID: pg(uuid.New()), EngineID: pg(engineID), CatalogID: pg(target), Identity: "u_1"}
	exec := db.QueryExecution{EngineID: run.EngineID, TargetCatalogID: run.CatalogID}
	want := []string{target.String(), joined.String()}
	slices.Sort(want)

	recorded, err := sqe.policies().Record(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if got := scopeIDs(t, recorded); !slices.Equal(got, want) {
		t.Fatalf("scope = %v, want %v", got, want)
	}
	if err := sqe.policies().Check(ctx, exec, recorded, identity); err != nil {
		t.Errorf("a policy on a catalog the run could not reach: %v", err)
	}

	// A catalog the run could reach gains a policy: denied, and the catalog is
	// then withheld, so a run without it is readable.
	later := sqe
	later.published = revisionOf(t, joined, "region = 'EU'")
	if err := later.policies().Check(ctx, exec, recorded, identity); !errors.Is(err, resultaccess.ErrPolicyChanged) {
		t.Errorf("a reachable catalog gained a policy: %v", err)
	}
	rerun, err := later.policies().Record(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if got := scopeIDs(t, rerun); !slices.Equal(got, []string{target.String()}) {
		t.Fatalf("scope of the rerun = %v, want the target alone", got)
	}
	if err := later.policies().Check(ctx, exec, rerun, identity); err != nil {
		t.Errorf("the rerun: %v", err)
	}

	// The engine starts enforcing after the run: still judged by what was
	// recorded.
	enforcing := later
	enforcing.engine = db.Engine{Kind: "sqe", Class: "federated", DataPolicies: true}
	if err := enforcing.policies().Check(ctx, exec, recorded, identity); !errors.Is(err, resultaccess.ErrPolicyChanged) {
		t.Errorf("starts enforcing: %v", err)
	}
	if err := enforcing.policies().Check(ctx, exec, rerun, identity); err != nil {
		t.Errorf("starts enforcing, rerun: %v", err)
	}

	// A Trino may run without the catalog guard, so every catalog bound to it
	// counts, whatever the workspace.
	disabled := uuid.New()
	trino := policyStore{
		engine: db.Engine{Kind: "trino", Class: "federated"},
		bindings: []db.CatalogBinding{
			{CatalogID: pg(joined), Enabled: true}, {CatalogID: pg(elsewhere), Enabled: true},
			{CatalogID: pg(uuid.New())}, {CatalogID: pg(disabled), Enabled: true},
		},
		disabled: pg(disabled), published: revision(t, ""),
	}
	recorded, err = trino.policies().Record(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	all := []string{target.String(), joined.String(), elsewhere.String()}
	slices.Sort(all)
	if got := scopeIDs(t, recorded); !slices.Equal(got, all) {
		t.Fatalf("trino scope = %v, want %v", got, all)
	}

	// Scope that cannot be read records nothing.
	for name, change := range map[string]func(s *policyStore){
		"bindings":  func(s *policyStore) { s.scopeErr = errors.New("database down") },
		"published": func(s *policyStore) { s.publishedErr = errors.New("database down") },
	} {
		for _, base := range []policyStore{sqe, trino} {
			change(&base)
			got, err := base.policies().Record(ctx, run)
			if err == nil || got.Scope != nil || got.Effect != nil {
				t.Errorf("%s unreadable on %s: recorded %+v, %v", name, base.engine.Kind, got, err)
			}
		}
	}

	// An empty list reaches nothing; it never reads as every catalog. A value
	// that is not a list is an error.
	empty := resultaccess.Recorded{Scope: []byte("[]")}
	if err := sqe.policies().Check(ctx, exec, empty, identity); err != nil {
		t.Errorf("empty scope: %v", err)
	}
	for _, bad := range []string{"null", "{", `"a"`} {
		err := sqe.policies().Check(ctx, exec, resultaccess.Recorded{Scope: []byte(bad)}, identity)
		if err == nil || errors.Is(err, resultaccess.ErrPolicyChanged) {
			t.Errorf("scope %s: %v, want its error", bad, err)
		}
	}
}

// An engine that stops enforcing after the run: the recorded effect still
// decides.
func TestEngineStopsEnforcing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eu := revision(t, "region = 'EU'")
	s := policyStore{published: eu, active: eu, engine: db.Engine{DataPolicies: true, Class: "federated"}}
	run := resultaccess.Run{EngineID: pg(uuid.New()), CatalogID: pg(catalogA), Identity: "u_1"}
	exec := db.QueryExecution{EngineID: run.EngineID, TargetCatalogID: run.CatalogID}
	recorded, err := s.policies().Record(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	s.engine.DataPolicies = false
	if err := s.policies().Check(ctx, exec, recorded, identity); err != nil {
		t.Errorf("same policies: %v", err)
	}
	s.published = revision(t, "region = 'US'")
	if err := s.policies().Check(ctx, exec, recorded, identity); !errors.Is(err, resultaccess.ErrPolicyChanged) {
		t.Errorf("changed: %v", err)
	}
}
