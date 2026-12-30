package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	"github.com/maltzsama/baleia/internal/ws"
	"github.com/maltzsama/baleia/internal/wsticket"
)

// TestStreamVisibility: the execution stream is open to who may read the
// execution over HTTP, and everyone else gets one answer that does not say
// whether it exists.
func TestStreamVisibility(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	q := repo.New(gdb)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	user := func(email, role string) db.UUID {
		password := "x"
		u := model.User{ID: model.UUID(repo.NewUUID()), Name: email, Email: model.Text(email), Role: model.Text(role), PasswordHash: &password}
		must(gdb.Create(&u).Error)
		return repo.PGUUID(string(u.ID))
	}
	owner, runner := user("owner@ws.test", "member"), user("runner@ws.test", "member")
	admin, outsideAdmin := user("admin@ws.test", "admin"), user("outside-admin@ws.test", "admin")
	wsAdmin, plain := user("ws-admin@ws.test", "member"), user("plain@ws.test", "member")
	outsider, suspended := user("outsider@ws.test", "member"), user("suspended@ws.test", "admin")
	workspace := func(name string) db.UUID {
		w, err := q.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: name, Type: "personal", PolarisCatalogName: name, OwnerUserID: owner})
		must(err)
		return w.ID
	}
	home, other := workspace("home"), workspace("other")
	join := func(ws, id db.UUID, role string) {
		must(gdb.Create(&model.WorkspaceMember{
			WorkspaceID: model.UUID(ws.String()), UserID: model.UUID(id.String()), Role: role, Source: "manual",
		}).Error)
	}
	join(home, runner, "viewer")
	join(home, admin, "viewer")
	join(home, wsAdmin, "admin")
	join(home, plain, "editor")
	join(home, suspended, "viewer")
	join(other, plain, "viewer")
	must(gdb.Model(&model.User{}).Where("id = ?", suspended.String()).Update("status", "suspended").Error)

	exec, err := q.CreateQueryExecution(ctx, db.CreateQueryExecutionParams{WorkspaceID: home, UserID: runner, Status: "running", Sql: "SELECT 'runner-sql'"})
	must(err)
	_, err = q.CreateQueryStatement(ctx, db.CreateQueryStatementParams{ExecutionID: exec.ID, Position: 1, Sql: "SELECT 'runner-sql'", Status: "pending"})
	must(err)
	execID := uuid.UUID(exec.ID.Bytes).String()

	serve := func(store wsStore) (*httptest.Server, *wsticket.Store) {
		tickets := wsticket.New()
		h := ws.New(nil, wsQuerier{q: store}, "", nil, "", "", "", "", false)
		h.SetTickets(tickets)
		mux := http.NewServeMux()
		mux.HandleFunc("/ws/{id}/{execution_id}", h.StreamExecution)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv, tickets
	}
	// stream is the first event, or the status and body of a refusal.
	stream := func(srv *httptest.Server, tickets *wsticket.Store, who, ws db.UUID, execution, bound string) (string, int, string) {
		t.Helper()
		token, _ := tickets.Issue(who.String(), bound)
		url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/" + ws.String() + "/" + execution + "?ticket=" + token
		conn, resp, err := websocket.DefaultDialer.Dial(url, nil)
		if err != nil {
			if resp == nil {
				t.Fatalf("dial: %v", err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			return "", resp.StatusCode, string(body)
		}
		_ = resp.Body.Close()
		defer func() { _ = conn.Close() }()
		_, data, err := conn.ReadMessage()
		must(err)
		return string(data), resp.StatusCode, ""
	}

	srv, tickets := serve(q)
	const refusal = "execution not found\n"
	missing := uuid.NewString()
	for _, tc := range []struct {
		name      string
		who, ws   db.UUID
		execution string
		bound     string
		streams   bool
	}{
		{"who ran it", runner, home, execID, execID, true},
		{"global admin in the workspace", admin, home, execID, execID, true},
		{"structural owner", owner, home, execID, execID, true},
		{"unbound ticket of who ran it", runner, home, execID, "", true},
		{"member with the workspace admin role", wsAdmin, home, execID, execID, false},
		{"plain member", plain, home, execID, execID, false},
		{"plain member, unbound ticket", plain, home, execID, "", false},
		{"non-member", outsider, home, execID, execID, false},
		{"global admin outside the workspace", outsideAdmin, home, execID, execID, false},
		{"suspended admin", suspended, home, execID, execID, false},
		{"another workspace of the owner", owner, other, execID, execID, false},
		{"another workspace of a member", plain, other, execID, "", false},
		{"an execution that does not exist", runner, home, missing, "", false},
	} {
		event, code, body := stream(srv, tickets, tc.who, tc.ws, tc.execution, tc.bound)
		switch {
		case tc.streams:
			if !strings.Contains(event, `"type":"snapshot"`) || !strings.Contains(event, "runner-sql") {
				t.Errorf("%s: %d %q %q, want the snapshot", tc.name, code, event, body)
			}
		case code != http.StatusNotFound || body != refusal:
			t.Errorf("%s: %d %q %q, want 404 %q", tc.name, code, event, body, refusal)
		}
	}

	// What cannot be told is refused.
	for name, store := range map[string]wsStore{
		"user":      failingUser{q},
		"owner":     failingOwner{q},
		"execution": failingExecution{q},
	} {
		srv, tickets := serve(store)
		event, code, _ := stream(srv, tickets, owner, home, execID, execID)
		if code != http.StatusServiceUnavailable || event != "" {
			t.Errorf("%s lookup failing: %d %q, want 503", name, code, event)
		}
	}
}

type failingUser struct{ *repo.Repo }

func (failingUser) GetUserByID(context.Context, db.UUID) (db.User, error) {
	return db.User{}, errors.New("database down")
}

type failingOwner struct{ *repo.Repo }

func (failingOwner) IsWorkspaceStructuralOwner(context.Context, db.IsWorkspaceStructuralOwnerParams) (bool, error) {
	return false, errors.New("database down")
}

type failingExecution struct{ *repo.Repo }

func (failingExecution) GetQueryExecutionByIDAndWorkspace(context.Context, db.GetQueryExecutionByIDAndWorkspaceParams) (db.QueryExecution, error) {
	return db.QueryExecution{}, errors.New("database down")
}
