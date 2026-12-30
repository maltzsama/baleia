package resultaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
)

// ErrPolicyChanged refuses stored rows that the data policies of today would
// not produce for their runner, or that nothing says they would.
var ErrPolicyChanged = errors.New("resultaccess: the data policies changed since the query ran")

const (
	// classDirect is engines.class of an engine that serves its own catalog
	// only.
	classDirect = "direct"
	// kindSQE is engines.kind of an SQE server.
	kindSQE = "sqe"
)

// Revisions reads what was published and what each engine enforces;
// *repo.DataPolicies implements it.
type Revisions interface {
	PublishedRevision(ctx context.Context) (datapolicy.Revision, error)
	GetRevision(ctx context.Context, id uuid.UUID) (datapolicy.Revision, error)
	EngineStatus(ctx context.Context, engineID uuid.UUID) (datapolicy.EngineStatus, error)
}

// Engines reads engine rows and the catalogs a session may reach on one;
// *repo.Repo implements it.
type Engines interface {
	GetEngineByID(ctx context.Context, id db.UUID) (db.Engine, error)
	ListWorkspaceTargets(ctx context.Context, workspaceID db.UUID) ([]db.ListWorkspaceTargetsRow, error)
	ListBindingsByEngine(ctx context.Context, engineID db.UUID) ([]db.CatalogBinding, error)
	GetCatalogByID(ctx context.Context, id db.UUID) (db.Catalog, error)
}

// Policies ties stored rows to the data policies that filtered them
// (ADR 0028): the worker records their effect on the runner before a statement
// runs, or on an engine that applies none the catalogs it could reach, and
// every read compares that with the published revision.
type Policies struct {
	// Enabled is BALEIA_DATA_POLICIES=opa.
	Enabled   bool
	Revisions Revisions
	Engines   Engines
}

// Run is a statement about to run.
type Run struct {
	WorkspaceID, EngineID, CatalogID db.UUID
	// Identity is who the engine sees; empty is Baleia's own, which no policy
	// filters and no scope limits.
	Identity string
}

// Recorded is what a statement keeps about the data policies of its run. The
// zero value is not known.
type Recorded struct {
	// Effect digests what the policies did to the runner, on an engine that
	// applies them.
	Effect *string
	// Scope is the JSON list of catalog ids the run could reach, on an engine
	// that applies none: only their policies concern its rows.
	Scope []byte
}

// RecordedBy is what statement keeps; a nil statement keeps nothing.
func RecordedBy(statement *db.QueryStatement) Recorded {
	if statement == nil {
		return Recorded{}
	}
	return Recorded{Effect: statement.PolicyEffect, Scope: statement.PolicyScope}
}

// Record is what to store on a statement before it runs.
//
// On an engine that applies policies it is the effect of the revision the
// engine's OPA last reported active, not of the published one, which OPA picks
// up seconds later. It is recorded only when both agree: OPA may have
// activated a newer revision it has not reported yet, and the run must never
// be credited with a policy it may not have run under.
//
// On a federated engine that applies none, it is the catalogs the run could
// reach. A direct engine serves its target's alone, which the read knows.
func (p Policies) Record(ctx context.Context, run Run) (Recorded, error) {
	if !p.Enabled || run.Identity == "" {
		return Recorded{}, nil
	}
	if p.Revisions == nil || p.Engines == nil {
		return Recorded{}, errors.New("resultaccess: data policies are on without a store")
	}
	engine, err := p.Engines.GetEngineByID(ctx, run.EngineID)
	if err != nil {
		return Recorded{}, fmt.Errorf("engine: %w", err)
	}
	switch {
	case engine.Class == classDirect:
		return Recorded{}, nil
	case !datapolicy.Enforced(engine):
		scope, err := p.reachable(ctx, engine, run)
		if err != nil {
			return Recorded{}, fmt.Errorf("catalog scope: %w", err)
		}
		return Recorded{Scope: scope}, nil
	}
	effect, err := p.appliedEffect(ctx, engine, run)
	return Recorded{Effect: effect}, err
}

// appliedEffect is the effect on an engine that applies policies, nil when the
// revision it runs and the published one do not agree for the runner.
func (p Policies) appliedEffect(ctx context.Context, engine db.Engine, run Run) (*string, error) {
	status, err := p.Revisions.EngineStatus(ctx, uuid.UUID(run.EngineID.Bytes))
	if err != nil {
		return nil, fmt.Errorf("engine status: %w", err)
	}
	activeID, err := uuid.Parse(status.ActiveRevision)
	if err != nil {
		return nil, fmt.Errorf("the engine reports no active revision: %w", err)
	}
	active, err := p.Revisions.GetRevision(ctx, activeID)
	if err != nil {
		return nil, fmt.Errorf("active revision: %w", err)
	}
	published, err := p.Revisions.PublishedRevision(ctx)
	if err != nil {
		return nil, fmt.Errorf("published revision: %w", err)
	}
	scope := scopeOf(engine, run.CatalogID)
	ran, err := effect(active, run.Identity, scope)
	if err != nil {
		return nil, err
	}
	now, err := effect(published, run.Identity, scope)
	if err != nil {
		return nil, err
	}
	if ran != now {
		return nil, nil
	}
	return &ran, nil
}

// reachable is the ids of the catalogs a session on an engine without data
// policies may reach, with the target's. An SQE server holds each session to
// the workspace's (it is checked to apply the signed scope, ADR 0032). Any
// other engine may run without the catalog guard that does, which Baleia
// cannot verify, so every catalog bound to it counts, whatever the workspace.
//
// Catalogs withheld from an engine that follows a connection (ADR 0032) are
// left out. The published revision is read here, not taken from the target
// rows: those withhold everything when it cannot be read, which would record a
// scope that no policy ever touches.
func (p Policies) reachable(ctx context.Context, engine db.Engine, run Run) ([]byte, error) {
	policied, err := p.policiedCatalogs(ctx)
	if err != nil {
		return nil, err
	}
	withheld := func(id db.UUID) bool {
		return engine.CatalogConnectionID.Valid && policied[uuid.UUID(id.Bytes).String()]
	}
	ids := []string{}
	add := func(id db.UUID) {
		if id.Valid {
			ids = append(ids, uuid.UUID(id.Bytes).String())
		}
	}
	add(run.CatalogID)
	if engine.Kind == kindSQE {
		if !run.WorkspaceID.Valid {
			return nil, errors.New("no workspace")
		}
		rows, err := p.Engines.ListWorkspaceTargets(ctx, run.WorkspaceID)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.EngineID.Bytes == run.EngineID.Bytes && r.BindingEnabled && r.EngineEnabled && r.CatalogEnabled && !withheld(r.CatalogID) {
				add(r.CatalogID)
			}
		}
	} else {
		bindings, err := p.Engines.ListBindingsByEngine(ctx, run.EngineID)
		if err != nil {
			return nil, err
		}
		for _, b := range bindings {
			if !b.Enabled || withheld(b.CatalogID) {
				continue
			}
			catalog, err := p.Engines.GetCatalogByID(ctx, b.CatalogID)
			if err != nil {
				return nil, err
			}
			if catalog.Enabled {
				add(b.CatalogID)
			}
		}
	}
	slices.Sort(ids)
	return json.Marshal(slices.Compact(ids))
}

// policiedCatalogs is the catalogs the published revision holds policies for.
func (p Policies) policiedCatalogs(ctx context.Context) (map[string]bool, error) {
	published, err := p.Revisions.PublishedRevision(ctx)
	if errors.Is(err, datapolicy.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("published revision: %w", err)
	}
	var content datapolicy.Content
	if err := json.Unmarshal(published.Content, &content); err != nil {
		return nil, fmt.Errorf("read revision %s: %w", published.ID, err)
	}
	out := make(map[string]bool, len(content.Catalogs))
	for id, catalog := range content.Catalogs {
		out[id] = len(catalog.Tables) > 0
	}
	return out, nil
}

// Check reports whether rows stored by exec with the recorded effect may be
// read by its runner now: ErrPolicyChanged when not, any other error when that
// cannot be told, in which case they must not be served either. identity is
// the runner's Trino identity, looked up only when a revision applies.
func (p Policies) Check(ctx context.Context, exec db.QueryExecution, recorded Recorded, identity func(context.Context) (string, error)) error {
	if !p.Enabled {
		return nil
	}
	if p.Revisions == nil || p.Engines == nil {
		return errors.New("resultaccess: data policies are on without a store")
	}
	published, err := p.Revisions.PublishedRevision(ctx)
	if errors.Is(err, datapolicy.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("published revision: %w", err)
	}
	scope, err := p.readScope(ctx, exec, recorded)
	if err != nil {
		return err
	}
	who, err := identity(ctx)
	if err != nil {
		return fmt.Errorf("runner identity: %w", err)
	}
	current, err := effect(published, who, scope)
	if err != nil {
		return err
	}
	if current == "" || (recorded.Effect != nil && *recorded.Effect == current) {
		return nil
	}
	return ErrPolicyChanged
}

// readScope is the catalogs whose policies concern the stored rows. What the
// run recorded wins over what its engine is now.
func (p Policies) readScope(ctx context.Context, exec db.QueryExecution, recorded Recorded) ([]string, error) {
	if recorded.Scope != nil {
		var ids []string
		if err := json.Unmarshal(recorded.Scope, &ids); err != nil {
			return nil, fmt.Errorf("recorded catalog scope: %w", err)
		}
		// nil would read as every catalog, and "null" decodes to it.
		if ids == nil {
			return nil, errors.New("recorded catalog scope is not a list")
		}
		return ids, nil
	}
	// An engine that cannot be named is not known to be direct: every catalog
	// is compared.
	if !exec.EngineID.Valid {
		return nil, nil
	}
	engine, err := p.Engines.GetEngineByID(ctx, exec.EngineID)
	switch {
	case errors.Is(err, db.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("engine: %w", err)
	}
	return scopeOf(engine, exec.TargetCatalogID), nil
}

// scopeOf is the catalogs a run's rows can come from: its target's alone on a
// direct engine, every catalog (nil) otherwise, since a query joins across
// them and the tables read out of its SQL miss what views read.
func scopeOf(engine db.Engine, catalogID db.UUID) []string {
	if engine.Class != classDirect || !catalogID.Valid {
		return nil
	}
	return []string{uuid.UUID(catalogID.Bytes).String()}
}

func effect(rev datapolicy.Revision, identity string, scope []string) (string, error) {
	var content datapolicy.Content
	if err := json.Unmarshal(rev.Content, &content); err != nil {
		return "", fmt.Errorf("read revision %s: %w", rev.ID, err)
	}
	return datapolicy.Effect(content, identity, scope)
}

// StatementOf finds the statement whose stored rows are under key, nil when
// none is.
func StatementOf(statements []db.QueryStatement, key string) *db.QueryStatement {
	for i := range statements {
		if k := statements[i].ResultKey; k != nil && *k == key {
			return &statements[i]
		}
	}
	return nil
}
