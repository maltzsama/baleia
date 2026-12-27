package api

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	sqeengine "github.com/maltzsama/baleia/internal/queryengine/sqe"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

type sessionEndQuerier struct {
	*fakeQuerier
	targets []db.ListWorkspaceTargetsRow
}

func (f sessionEndQuerier) ListWorkspaceTargets(context.Context, db.UUID) ([]db.ListWorkspaceTargetsRow, error) {
	return f.targets, nil
}

func TestGetExecutionSaysWhereItsSessionEnded(t *testing.T) {
	t.Parallel()
	id := func(n byte) db.UUID { return db.UUID{Bytes: [16]byte{n}, Valid: true} }
	row := func(binding, engine byte, catalog string) db.ListWorkspaceTargetsRow {
		return db.ListWorkspaceTargetsRow{
			BindingID: id(binding), EngineID: id(engine), CatalogID: id(binding), EngineCatalogName: catalog,
			BindingEnabled: true, EngineEnabled: true, CatalogEnabled: true,
		}
	}
	withheld := row(6, 1, "masked")
	withheld.PolicyWithheld = true
	disabled := row(7, 1, "off")
	disabled.BindingEnabled = false
	targets := []db.ListWorkspaceTargetsRow{
		row(9, 1, "sales"), row(2, 1, "sales"), row(3, 1, "other"), row(4, 2, "elsewhere"), withheld, disabled,
	}

	ran := func(sql string) db.QueryStatement { return db.QueryStatement{Sql: sql, Status: "finished"} }
	failed := func(sql string) db.QueryStatement { return db.QueryStatement{Sql: sql, Status: "failed"} }
	moved := func(binding byte, catalog, schema string) *ExecutionSessionEnd {
		end := &ExecutionSessionEnd{EngineCatalog: catalog, Schema: schema}
		if binding != 0 {
			b := openapi_types.UUID(id(binding).Bytes)
			end.BindingId = &b
		}
		return end
	}

	tests := []struct {
		name       string
		kind       string
		status     string
		statements []db.QueryStatement
		want       *ExecutionSessionEnd
	}{
		{name: "USE schema keeps the run's binding", statements: []db.QueryStatement{ran("USE s2")}, want: moved(2, "sales", "s2")},
		{name: "USE catalog.schema", statements: []db.QueryStatement{ran("use other.s2")}, want: moved(3, "other", "s2")},
		{name: "SET CATALOG keeps the schema", statements: []db.QueryStatement{ran("SET CATALOG other")}, want: moved(3, "other", "s1")},
		{
			name:       "several in one script",
			statements: []db.QueryStatement{ran("USE s2"), ran("SELECT 1"), ran("USE CATALOG other"), ran(`USE "S3"`)},
			want:       moved(3, "other", "S3"),
		},
		{name: "back where it started", statements: []db.QueryStatement{ran("USE other.s2"), ran("USE sales.s1")}},
		{name: "no USE", statements: []db.QueryStatement{ran("SELECT 1"), ran("EXPLAIN USE other.s2")}},
		{
			name: "a statement that failed after a USE", status: "failed",
			statements: []db.QueryStatement{ran("USE other.s2"), failed("SELECT x")}, want: moved(3, "other", "s2"),
		},
		{name: "a USE that failed", status: "failed", statements: []db.QueryStatement{failed("USE other.s2")}},
		{name: "cancelled", status: "cancelled", statements: []db.QueryStatement{ran("USE s2")}, want: moved(2, "sales", "s2")},
		{name: "still running", status: "running", statements: []db.QueryStatement{ran("USE s2")}},
		{name: "a catalog out of the workspace", statements: []db.QueryStatement{ran("USE gone.s2")}, want: moved(0, "gone", "s2")},
		{name: "a catalog on another engine", statements: []db.QueryStatement{ran("SET CATALOG elsewhere")}, want: moved(0, "elsewhere", "s1")},
		{name: "a catalog withheld from the engine", statements: []db.QueryStatement{ran("SET CATALOG masked")}, want: moved(0, "masked", "s1")},
		{name: "a disabled binding", statements: []db.QueryStatement{ran("SET CATALOG off")}, want: moved(0, "off", "s1")},
		{name: "another engine kind", kind: "trino", statements: []db.QueryStatement{ran("USE other.s2")}},
	}

	kinds, err := queryengine.NewRegistry(sqeengine.Spec(dialect.NewRegistry().MustGet(dialect.SQE), nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			kind, status := tt.kind, tt.status
			if kind == "" {
				kind = sqeengine.Kind
			}
			if status == "" {
				status = "finished"
			}
			snapshot, err := queryengine.Target{EngineKind: kind, EngineCatalog: "sales", Schema: "s1"}.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			q := sessionEndQuerier{
				fakeQuerier: &fakeQuerier{
					hasWorkspaceAccess: true,
					exec: db.QueryExecution{
						ID: id(0xBB), Status: status, TargetSnapshot: snapshot, EngineID: id(1), TargetBindingID: id(2),
					},
					statements: tt.statements,
				},
				targets: targets,
			}
			h := testAPI(handlerFields{queries: q, kinds: registryKinds{r: kinds}})
			wsID, execID := execRequest()
			resp, err := h.GetExecution(testContext(), GetExecutionRequestObject{Id: wsID, ExecutionId: execID})
			if err != nil {
				t.Fatal(err)
			}
			got, ok := resp.(GetExecution200JSONResponse)
			if !ok {
				t.Fatalf("response = %T, want 200", resp)
			}
			if !reflect.DeepEqual(tt.want, got.SessionEnd) {
				want, _ := json.Marshal(tt.want)
				have, _ := json.Marshal(got.SessionEnd)
				t.Errorf("session_end = %s, want %s", have, want)
			}
		})
	}
}
