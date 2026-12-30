package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
)

// publish publishes a revision of the fixture's catalog that filters
// sales.orders for everyone by expr, or has no policy when expr is empty.
// base is the revision it replaces.
func (f *resultFixture) publish(t *testing.T, expr string, base datapolicy.Revision) datapolicy.Revision {
	t.Helper()
	content := datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{}}
	if expr != "" {
		content.Catalogs[uuid.UUID(f.catalog).String()] = datapolicy.CatalogContent{
			Names: []string{"lake"},
			Tables: map[string]map[string]*datapolicy.TablePolicies{"sales": {"orders": {RowPolicies: []datapolicy.RowPolicy{{
				Name: "p", Mode: datapolicy.ModePermissive, Using: expr, To: []datapolicy.Subject{{Everyone: true}},
			}}}}},
		}
	}
	raw, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := repo.NewDataPolicies(f.gdb).PublishRevision(context.Background(),
		datapolicy.NewRevision(datapolicy.ReasonPublish, raw, time.Now().Add(time.Hour), nil), base.ID)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

// report is the engine's OPA saying it activated rev.
func (f *resultFixture) report(t *testing.T, rev datapolicy.Revision) {
	t.Helper()
	err := repo.NewDataPolicies(f.gdb).RecordEngineStatus(context.Background(), datapolicy.EngineStatus{
		EngineID: uuid.UUID(f.engineID.Bytes), ReportedAt: time.Now(), ActiveRevision: rev.ID.String(),
	})
	if err != nil {
		t.Fatal(err)
	}
}

// record is what the worker stores before a statement of the runner runs.
func (f *resultFixture) record(t *testing.T) *string {
	t.Helper()
	p := resultaccess.Policies{Enabled: true, Revisions: repo.NewDataPolicies(f.gdb), Engines: f.q}
	got, err := p.Record(context.Background(), resultaccess.Run{
		WorkspaceID: workspaceIDFromRequest(f.ws), EngineID: f.engineID, CatalogID: db.UUID{Bytes: f.catalog, Valid: true}, Identity: "u_" + f.runnerID,
	})
	if err != nil {
		t.Logf("record: %v", err)
	}
	return got.Effect
}

// expect reads the run over both result routes and the agent tool.
func (f *resultFixture) expect(t *testing.T, name string, spec runSpec, allowed bool) {
	t.Helper()
	spec.agentID = f.agentID
	id := f.run(t, spec)
	f.downloads()
	before := f.objects.count()
	code, body := f.readResults(t, f.runnerCtx, id)
	_, mcpErr := f.h.MCPResults(f.agentCtx, f.ws, id, 0, 10, 10, 1<<20)
	if allowed {
		if code != 200 || mcpErr != nil {
			t.Errorf("%s: %d %s, mcp %v, want the rows", name, code, body, mcpErr)
		}
		f.wantDownloads(t, name, 3, audit.Allowed, "")
		return
	}
	if code != 403 || !strings.Contains(body, "results_policy_changed") || !errors.Is(mcpErr, ErrResultsPolicyChanged) {
		t.Errorf("%s: %d %s, mcp %v, want results_policy_changed", name, code, body, mcpErr)
	}
	if f.objects.count() != before {
		t.Errorf("%s: storage was read", name)
	}
	f.wantDownloads(t, name, 3, audit.Denied, audit.ReasonPolicyChanged)
}

func TestResultsFollowTheDataPolicies(t *testing.T) {
	t.Parallel()
	f := newResultFixture(t)

	// Nothing published: nothing to compare.
	f.expect(t, "nothing published", runSpec{}, true)

	eu := f.publish(t, "region = 'EU'", datapolicy.Revision{})
	// The engine has not reported: the run records nothing.
	if got := f.record(t); got != nil {
		t.Fatalf("recorded %q without an engine status", *got)
	}
	f.expect(t, "status missing", runSpec{}, false)

	f.report(t, eu)
	effect := f.record(t)
	if effect == nil || *effect == "" {
		t.Fatalf("recorded = %v, want the effect of the filter", effect)
	}
	f.expect(t, "the same policies", runSpec{effect: effect}, true)
	f.expect(t, "stored before the effect was recorded", runSpec{}, false)

	// A re-issue is a new revision of the same content.
	again := f.publish(t, "region = 'EU'", eu)
	f.expect(t, "re-issued", runSpec{effect: effect}, true)

	us := f.publish(t, "region = 'US'", again)
	f.expect(t, "changed", runSpec{effect: effect}, false)

	// The engine still enforces the old revision: a run now is not credited
	// with either.
	if got := f.record(t); got != nil {
		t.Fatalf("recorded %q between the publish and the engine's activation", *got)
	}
	f.expect(t, "published between the engine's revision and the run", runSpec{effect: f.record(t)}, false)

	none := f.publish(t, "", us)
	f.expect(t, "policy removed", runSpec{effect: effect}, true)
	f.expect(t, "no effect and nothing recorded", runSpec{}, true)
	f.publish(t, "region = 'EU'", none)

	// A direct engine reads its own catalog: policies elsewhere do not touch
	// its results.
	creator, err := f.q.GetEngineByID(context.Background(), f.engineID)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := f.q.CreateCatalogConnection(context.Background(), db.CreateCatalogConnectionParams{
		ID: repo.PGUUID(repo.NewUUID()), Name: "results-direct", Type: "postgresql", Url: "postgres://db.test", CreatedBy: creator.CreatedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	direct, err := f.q.CreateEngine(context.Background(), db.CreateEngineParams{
		Name: "results_direct", Kind: "postgresql", Class: "direct", ConnectionID: conn.ID, IdentityMode: "connection", CreatedBy: creator.CreatedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	served := model.Catalog{ID: model.UUID(repo.NewUUID()), ConnectionID: model.UUID(conn.ID.String()), Name: "db", Origin: "native"}
	if err := f.gdb.Create(&served).Error; err != nil {
		t.Fatal(err)
	}
	f.expect(t, "direct engine", runSpec{engineID: direct.ID, catalogID: repo.PGUUID(string(served.ID))}, true)

	// With data policies off nothing is compared.
	f.h.settings.DataPolicy.Enabled = false
	f.expect(t, "policies off", runSpec{}, true)
}

// TestResultsPolicyCheckComesAfterTheRunnerCheck: allowed_actions and the
// runner refusal do not depend on the policies.
func TestResultsPolicyCheckComesAfterTheRunnerCheck(t *testing.T) {
	t.Parallel()
	f := newResultFixture(t)
	f.publish(t, "region = 'EU'", datapolicy.Revision{})
	id := f.run(t, runSpec{})
	if code, body := f.readResults(t, f.ownerCtx, id); code != 403 || !strings.Contains(body, "results_runner_only") {
		t.Errorf("owner: %d %s, want results_runner_only", code, body)
	}
	resp, err := f.h.GetExecution(f.runnerCtx, GetExecutionRequestObject{Id: f.ws, ExecutionId: id})
	if err != nil {
		t.Fatal(err)
	}
	// allowed_actions is the runner check only.
	got, ok := resp.(GetExecution200JSONResponse)
	if !ok || got.AllowedActions == nil || len(*got.AllowedActions) != 1 {
		t.Errorf("runner: %+v", resp)
	}
	if err := f.gdb.Model(&model.QueryStatement{}).Where("execution_id = ?", uuid.UUID(id).String()).Update("result_key", nil).Error; err != nil {
		t.Fatal(err)
	}
	// No statement owns the execution's key: nothing is known of its effect.
	whole, err := f.h.GetResults(f.runnerCtx, GetResultsRequestObject{Id: f.ws, ExecutionId: id})
	if err != nil || !isType[GetResults403JSONResponse](whole) {
		t.Errorf("unowned result key: %T %v, want 403", whole, err)
	}
}
