package activities

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
)

// TestExecuteScript_RecordsTheCatalogScope runs a script on a Trino without
// data policies over the real store: each statement keeps the catalogs bound
// to the engine, and a read is judged by their policies alone.
func TestExecuteScript_RecordsTheCatalogScope(t *testing.T) {
	gdb := testdb.New(t)
	ctx := context.Background()
	q := repo.New(gdb)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	password := "x"
	user := model.User{ID: model.UUID(repo.NewUUID()), Name: "u", Email: "scope@test", Role: "member", PasswordHash: &password}
	must(gdb.Create(&user).Error)
	userID := repo.PGUUID(string(user.ID))
	ws, err := q.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "w", Type: "personal", PolarisCatalogName: "w", OwnerUserID: userID})
	must(err)
	conn, err := q.CreateCatalogConnection(ctx, db.CreateCatalogConnectionParams{
		ID: repo.PGUUID(repo.NewUUID()), Name: "scope", Type: "trino", Url: "http://trino.test", CreatedBy: userID,
	})
	must(err)
	engine, err := q.CreateEngine(ctx, db.CreateEngineParams{
		Name: "scope_engine", Kind: "trino", Class: "federated", ConnectionID: conn.ID, IdentityMode: "connection", CreatedBy: userID,
	})
	must(err)
	catalog := func(name string, bound bool) uuid.UUID {
		id := uuid.New()
		must(gdb.Create(&model.Catalog{ID: model.UUID(id.String()), ConnectionID: model.UUID(conn.ID.String()), Name: model.Text(name), Origin: "native"}).Error)
		if bound {
			must(gdb.Create(&model.CatalogBinding{
				ID: model.UUID(repo.NewUUID()), CatalogID: model.UUID(id.String()), EngineID: model.UUID(engine.ID.String()),
				EngineCatalogName: model.Text(name), Mode: "native", Enabled: true, LifecycleState: "active",
			}).Error)
		}
		return id
	}
	bound, unbound := catalog("bound", true), catalog("unbound", false)

	exec, err := q.CreateQueryExecution(ctx, db.CreateQueryExecutionParams{
		WorkspaceID: ws.ID, UserID: userID, Status: "running", Sql: "SELECT 1", EngineID: engine.ID,
	})
	must(err)
	_, err = q.CreateQueryStatement(ctx, db.CreateQueryStatementParams{ExecutionID: exec.ID, Position: 1, Sql: "SELECT 1", Status: "pending"})
	must(err)

	policies := resultaccess.Policies{Enabled: true, Revisions: repo.NewDataPolicies(gdb), Engines: q}
	a := &Activities{dialects: dialect.NewRegistry(), store: q, engines: &fakeEngine{Engine: testTrino}, results: &fakeS3{}, cfg: testActivitiesConfig()}
	a.SetResultPolicies(policies)
	p := scriptParams("SELECT 1")
	p.ExecutionID = uuid.UUID(exec.ID.Bytes).String()
	p.Target.EngineID = engine.ID
	p.Identity.UserID = "u_" + string(user.ID)
	_, err = runScript(t, a, p)
	must(err)

	statement, err := q.GetQueryStatementByPosition(ctx, db.GetQueryStatementByPositionParams{ExecutionID: exec.ID, WorkspaceID: ws.ID, Position: 1})
	must(err)
	var scope []string
	must(json.Unmarshal(statement.PolicyScope, &scope))
	if statement.Status != "finished" || statement.PolicyEffect != nil || !slices.Equal(scope, []string{bound.String()}) {
		t.Fatalf("statement is %s with effect %v and scope %v, want the bound catalog's scope", statement.Status, statement.PolicyEffect, scope)
	}

	// publish filters a table of one catalog for everyone.
	var published datapolicy.Revision
	publish := func(id uuid.UUID) {
		raw, err := json.Marshal(datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{id.String(): {
			Names: []string{"c"},
			Tables: map[string]map[string]*datapolicy.TablePolicies{"s": {"t": {RowPolicies: []datapolicy.RowPolicy{{
				Name: "p", Mode: datapolicy.ModePermissive, Using: "true", To: []datapolicy.Subject{{Everyone: true}},
			}}}}},
		}}})
		must(err)
		published, err = repo.NewDataPolicies(gdb).PublishRevision(ctx,
			datapolicy.NewRevision(datapolicy.ReasonPublish, raw, time.Now().Add(time.Hour), nil), published.ID)
		must(err)
	}
	identity := func(context.Context) (string, error) { return p.Identity.UserID, nil }
	publish(unbound)
	if err := policies.Check(ctx, exec, resultaccess.RecordedBy(&statement), identity); err != nil {
		t.Errorf("a policy on a catalog not on the engine: %v", err)
	}
	// A publish is refused while such an engine serves the catalog, so it is
	// unbound first; the recorded scope still holds it.
	must(gdb.Where("catalog_id = ?", bound.String()).Delete(&model.CatalogBinding{}).Error)
	publish(bound)
	if err := policies.Check(ctx, exec, resultaccess.RecordedBy(&statement), identity); !errors.Is(err, resultaccess.ErrPolicyChanged) {
		t.Errorf("a reachable catalog gained a policy: %v", err)
	}
}
