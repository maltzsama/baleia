package api

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// A member who owns no connection reads the engines of their workspace, and no
// more of GET /engines than before (#1484).
func TestListWorkspaceEngines(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	f.h.CatalogHandlers.dialects = dialect.NewRegistry()
	ctx := context.Background()
	// A name that sorts first, on the engine the targets list last.
	if err := f.gdb.Model(&model.Engine{}).Where("id = ?", idString(f.trino)).Update("name", "alpha").Error; err != nil {
		t.Fatal(err)
	}

	user := func(email string) db.User {
		hash := "x"
		u, err := f.q.CreateUser(ctx, db.CreateUserParams{Name: email, Email: email, PasswordHash: &hash, Role: "member", AuthProvider: "local"})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	member := user("member@sqe.test")
	ws, err := f.q.GetWorkspaceByID(ctx, f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.NewTeams(f.gdb).AddTeamMember(ctx, db.AddTeamMemberParams{TeamID: ws.OwnerTeamID, UserID: member.ID, Role: "member"}); err != nil {
		t.Fatal(err)
	}
	asMember := ctxAs(member.ID.String(), "member")
	wsID := openapi_types.UUID(f.workspace.Bytes)

	list := func(t *testing.T) []WorkspaceEngine {
		t.Helper()
		resp, err := f.h.ListWorkspaceEngines(asMember, ListWorkspaceEnginesRequestObject{Id: wsID})
		got, ok := resp.(ListWorkspaceEngines200JSONResponse)
		if err != nil || !ok {
			t.Fatalf("engines = %#v, %v", resp, err)
		}
		return got
	}
	names := func(t *testing.T) []string {
		t.Helper()
		out := []string{}
		for _, e := range list(t) {
			out = append(out, e.Name)
		}
		return out
	}

	got := list(t)
	if len(got) != 2 || got[0].Name != "alpha" || got[1].Name != "lake" {
		t.Fatalf("engines = %s, want alpha then lake, each once", render(t, got))
	}
	lake := got[1]
	if lake.Id != f.engine || lake.Kind != "sqe" || lake.IdentityMode == "" || lake.Dialect == nil || lake.Capabilities == nil {
		t.Errorf("lake = %s, want its dialect and capabilities", render(t, lake))
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(render(t, lake)), &fields); err != nil {
		t.Fatal(err)
	}
	want := []string{"capabilities", "dialect", "id", "identity_mode", "kind", "name", "version"}
	if keys := slices.Sorted(maps.Keys(fields)); !slices.Equal(keys, want) {
		t.Errorf("fields = %v, want %v", keys, want)
	}

	if resp, err := f.h.ListEngines(asMember, ListEnginesRequestObject{}); err != nil || len(resp.(ListEngines200JSONResponse)) != 0 {
		t.Errorf("GET /engines = %#v, %v; want none for a member", resp, err)
	}
	resp, err := f.h.GetEngine(asMember, GetEngineRequestObject{Id: f.engine})
	if _, ok := resp.(GetEngine404JSONResponse); !ok || err != nil {
		t.Errorf("GET /engines/{id} = %#v, %v; want 404", resp, err)
	}
	outsider := user("outsider@sqe.test")
	denied, err := f.h.ListWorkspaceEngines(ctxAs(outsider.ID.String(), "member"), ListWorkspaceEnginesRequestObject{Id: wsID})
	if _, ok := denied.(ListWorkspaceEngines404JSONResponse); !ok || err != nil {
		t.Errorf("outsider = %#v, %v; want 404", denied, err)
	}

	set := func(row any, column string, value bool, where string, args ...any) {
		t.Helper()
		if err := f.gdb.Model(row).Where(where, args...).Update(column, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	trino := idString(f.trino)
	for _, step := range []struct {
		name  string
		apply func()
		want  []string
	}{
		{"one catalog withheld", func() { f.publish(t, f.sales) }, []string{"alpha", "lake"}},
		{"every catalog withheld", func() { f.publish(t, f.sales, f.ops) }, []string{"alpha"}},
		{"disabled binding", func() { set(&model.CatalogBinding{}, "enabled", false, "engine_id = ?", trino) }, []string{}},
		{"binding enabled again", func() { set(&model.CatalogBinding{}, "enabled", true, "engine_id = ?", trino) }, []string{"alpha"}},
		{"disabled engine", func() { set(&model.Engine{}, "enabled", false, "id = ?", trino) }, []string{}},
	} {
		step.apply()
		if got := names(t); !slices.Equal(got, step.want) {
			t.Errorf("%s: engines = %v, want %v", step.name, got, step.want)
		}
	}
}
