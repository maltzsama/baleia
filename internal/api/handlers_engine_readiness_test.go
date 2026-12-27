package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

func (f *followingFixture) member(t *testing.T, email, role string) db.User {
	t.Helper()
	password := "x"
	u, err := f.q.CreateUser(f.admin, db.CreateUserParams{Name: email, Email: email, PasswordHash: &password, Role: role, AuthProvider: "local"})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// Each state of GET /engines/{id}/readiness, asked against the fake SQE; no
// answer carries what the server said, a token or a catalog name.
func TestEngineReadiness(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	token := f.tokens.token
	ask := func(t *testing.T, user db.User, engine openapi_types.UUID, want string) {
		t.Helper()
		resp, err := f.h.GetEngineReadiness(ctxAs(idString(user.ID), user.Role), GetEngineReadinessRequestObject{Id: engine})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		if err := resp.VisitGetEngineReadinessResponse(rec); err != nil {
			t.Fatal(err)
		}
		body := rec.Body.String()
		for _, secret := range []string{token, "wh_sales", "wh_ops", "hidden_catalog", "scope"} {
			if strings.Contains(body, secret) {
				t.Errorf("the answer shows %q: %s", secret, body)
			}
		}
		var got EngineReadiness
		if rec.Code != http.StatusOK {
			if got := http.StatusText(rec.Code); got != want {
				t.Errorf("readiness = %d %s, want %s", rec.Code, body, want)
			}
			return
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		state := string(got.State)
		if got.Code != nil {
			state += " " + string(*got.Code)
		}
		if state != want {
			t.Errorf("readiness = %q, want %q", state, want)
		}
	}
	owner := db.User{ID: f.owner, Role: "admin"}
	outsider := f.member(t, "outsider@sqe.test", "admin")
	stranger := f.member(t, "stranger@sqe.test", "member")

	// A member who is no administrator and queries the engine through a workspace.
	viewer := f.member(t, "viewer@sqe.test", "member")
	ws, err := f.q.GetWorkspaceByID(f.admin, f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.NewTeams(f.gdb).AddTeamMember(f.admin, db.AddTeamMemberParams{TeamID: ws.OwnerTeamID, UserID: viewer.ID, Role: "member"}); err != nil {
		t.Fatal(err)
	}

	// The order matters: a pass is kept for a minute for the OAuth client,
	// and a result that says nothing of the server is not kept.
	ask(t, stranger, f.engine, "Not Found")
	ask(t, outsider, f.engine, "not_checked no_catalog")
	f.tokens.local = idString(outsider.ID)
	ask(t, outsider, f.engine, "not_checked user_sign_in_required")
	f.stub.set(true, "wh_sales")
	ask(t, owner, f.engine, "not_checked unreachable")
	f.stub.set(false, "wh_sales", "wh_ops")
	ask(t, owner, f.engine, "ready")
	if got := f.stub.lastScope(); len(got) != 0 {
		t.Errorf("unscoped probe carried %v", got)
	}
	ask(t, outsider, f.engine, "not_checked user_sign_in_required")
	f.tokens.local = ""
	ask(t, outsider, f.engine, "ready")
	ask(t, viewer, f.engine, "ready")

	ask(t, owner, openapi_types.UUID(f.trino.Bytes), "not_applicable")
	ask(t, owner, openapi_types.UUID(uuid.New()), "Not Found")
}

func TestEngineReadiness_Blocked(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	f.stub.ignoresScope.Store(true)
	resp, err := f.h.GetEngineReadiness(f.admin, GetEngineReadinessRequestObject{Id: f.engine})
	got, ok := resp.(GetEngineReadiness200JSONResponse)
	if err != nil || !ok || got.State != EngineReadinessStateBlocked || got.Code != nil {
		t.Fatalf("readiness = %#v, %v; want blocked", resp, err)
	}
	// The refusal is kept, as a session's is.
	before := f.stub.statements.Load()
	resp, err = f.h.GetEngineReadiness(f.admin, GetEngineReadinessRequestObject{Id: f.engine})
	got, ok = resp.(GetEngineReadiness200JSONResponse)
	if err != nil || !ok || got.State != EngineReadinessStateBlocked || f.stub.statements.Load() != before {
		t.Errorf("second readiness = %#v, %v, %d statements", resp, err, f.stub.statements.Load()-before)
	}
}

// An engine that follows a connection keeps its bindings, so none offers
// delete; another engine's still does.
func TestBindingActions_FollowedEngine(t *testing.T) {
	t.Parallel()
	f := newWithheldFixture(t)
	for engine, deletes := range map[openapi_types.UUID]bool{f.engine: false, openapi_types.UUID(f.trino.Bytes): true} {
		listed, err := f.h.ListEngineBindings(f.admin, ListEngineBindingsRequestObject{Id: engine})
		got, ok := listed.(ListEngineBindings200JSONResponse)
		if err != nil || !ok || len(got) == 0 {
			t.Fatalf("bindings = %#v, %v", listed, err)
		}
		acts := *got[0].AllowedActions
		if slices.Contains(acts, CatalogBindingAllowedActionDelete) != deletes || !slices.Contains(acts, CatalogBindingAllowedActionUpdate) {
			t.Errorf("actions of a binding of %s = %v", engine, acts)
		}
	}
}
