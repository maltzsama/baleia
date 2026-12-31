package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"
)

// failWrites makes every write matching event fail, so a test can break the
// second write of a handler and check the first one was rolled back. An event
// is "INSERT ON <table>" or "UPDATE OF <column> ON <table>". It registers GORM
// callbacks rather than a database trigger, so it is portable across
// PostgreSQL, MySQL and MariaDB (ADR 0020).
func failWrites(t *testing.T, pool *gorm.DB, event string) {
	t.Helper()
	refused := errors.New("test: write refused")
	switch {
	case strings.HasPrefix(event, "INSERT ON "):
		table := strings.TrimPrefix(event, "INSERT ON ")
		if err := pool.Callback().Create().Before("gorm:create").Register("test:fail_writes:create:"+table, func(db *gorm.DB) {
			if statementTable(db) == table {
				_ = db.AddError(refused)
			}
		}); err != nil {
			t.Fatal(err)
		}
	case strings.HasPrefix(event, "UPDATE OF "):
		column, table, ok := strings.Cut(strings.TrimPrefix(event, "UPDATE OF "), " ON ")
		if !ok {
			t.Fatalf("failWrites: unknown event %q", event)
		}
		if err := pool.Callback().Update().Before("gorm:update").Register("test:fail_writes:update:"+table+":"+column, func(db *gorm.DB) {
			if statementTable(db) == table && statementSets(db, column) {
				_ = db.AddError(refused)
			}
		}); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("failWrites: unknown event %q", event)
	}
}

// statementTable is the table a statement writes to.
func statementTable(db *gorm.DB) string {
	if db.Statement.Table != "" {
		return db.Statement.Table
	}
	if db.Statement.Schema != nil {
		return db.Statement.Schema.Table
	}
	return ""
}

// statementSets reports whether an UPDATE sets column. A map update keeps the
// column names as keys of Statement.Dest; a struct update names the written
// columns in Statement.Selects.
func statementSets(db *gorm.DB, column string) bool {
	if dest, ok := db.Statement.Dest.(map[string]any); ok {
		_, set := dest[column]
		return set
	}
	if len(db.Statement.Selects) > 0 {
		for _, name := range db.Statement.Selects {
			if name == column || name == "*" {
				return true
			}
		}
		return false
	}
	return true
}

// TestInviteUser_TokenFailureLeavesNoUser: when the invite token cannot be
// stored, the user is not created either, so the invite can be retried (#376).
func TestInviteUser_TokenFailureLeavesNoUser(t *testing.T) {
	t.Parallel()
	f := newAuditFixture(t)
	failWrites(t, f.pool, "INSERT ON password_reset_tokens")

	if _, err := f.h.InviteUser(ctxAs(f.admin, "admin"), InviteUserRequestObject{Body: &InviteUserRequest{Email: "new@x.io", Role: "member"}}); err == nil {
		t.Fatal("invite with a failed token write returned no error")
	}
	if _, err := repo.New(f.pool).GetUserByEmail(context.Background(), "new@x.io"); !errors.Is(err, db.ErrNoRows) {
		t.Fatalf("user after a failed invite: err = %v, want no rows", err)
	}
}

// TestUpdateAgent_StatusFailureKeepsTheName: a PATCH whose status write fails
// leaves the name as it was (#376).
func TestUpdateAgent_StatusFailureKeepsTheName(t *testing.T) {
	t.Parallel()
	f := newAgentsFixture(t, true)
	agent := f.createAgent(t, f.owner, "etl-agent")
	failWrites(t, f.pool, "UPDATE OF status ON agents")

	name, disabled := "renamed", UpdateAgentRequestStatusDisabled
	if _, err := f.h.UpdateAgent(f.owner, UpdateAgentRequestObject{
		AgentId: openapi_types.UUID(agent.Id), Body: &UpdateAgentJSONRequestBody{Name: &name, Status: &disabled},
	}); err == nil {
		t.Fatal("update with a failed status write returned no error")
	}
	id, err := uuidFromString(agent.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.New(f.pool).GetAgentByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "etl-agent" {
		t.Fatalf("name after a failed update = %q, want etl-agent", got.Name)
	}
}
