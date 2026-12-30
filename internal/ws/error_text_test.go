package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/wsticket"
)

// failedRun is one failed execution of a runner that everyone here may see, as
// its workspace's owner or an admin would.
type failedRun struct {
	runner  db.UUID
	message string
}

func (failedRun) MayStream(context.Context, db.UUID, db.UUID, db.UUID) (bool, error) {
	return true, nil
}

func (f failedRun) GetQueryExecutionByIDAndWorkspace(_ context.Context, id, ws db.UUID) (QuerierQueryExecution, error) {
	return QuerierQueryExecution{ID: id, WorkspaceID: ws, UserID: f.runner, Status: "failed", Sql: "SELECT 1"}, nil
}

func (f failedRun) ListQueryStatementsByWorkspace(context.Context, db.UUID, db.UUID) ([]QuerierQueryStatement, error) {
	code := "syntax"
	return []QuerierQueryStatement{{Position: 1, Status: "failed", ErrorCode: &code, ErrorMessage: &f.message}}, nil
}

func TestStreamHidesErrorTextFromOthers(t *testing.T) {
	t.Parallel()
	runner := uuid.New()
	querier := failedRun{runner: db.UUID{Bytes: runner, Valid: true}, message: "Cannot cast 'ada@example.com' to integer"}
	tickets := wsticket.New()
	h := New(nil, querier, "", nil, "", "", "", "", false)
	h.SetTickets(tickets)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/{id}/{execution_id}", h.StreamExecution)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	for _, tc := range []struct {
		name string
		user uuid.UUID
		text bool
	}{{"runner", runner, true}, {"someone else", uuid.New(), false}} {
		execution := uuid.New().String()
		token, _ := tickets.Issue(tc.user.String(), execution)
		url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/" + uuid.New().String() + "/" + execution + "?ticket=" + token
		conn, resp, err := websocket.DefaultDialer.Dial(url, nil)
		if err != nil {
			t.Fatalf("%s: dial: %v", tc.name, err)
		}
		_ = resp.Body.Close()
		_, data, err := conn.ReadMessage()
		_ = conn.Close()
		if err != nil {
			t.Fatalf("%s: read: %v", tc.name, err)
		}
		event := string(data)
		if !strings.Contains(event, `"type":"snapshot"`) || !strings.Contains(event, `"error_code":"syntax"`) {
			t.Fatalf("%s: snapshot = %s", tc.name, event)
		}
		if got := strings.Contains(event, "ada@example.com"); got != tc.text {
			t.Errorf("%s: snapshot carries the error text: %v, want %v", tc.name, got, tc.text)
		}
	}
}
