package repo_test

import (
	"context"
	"testing"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
)

// Starting a statement stores the data policy effect its rows are later read
// against.
func TestStartQueryStatementStoresThePolicyEffect(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	q := repo.New(gdb)
	password := "x"
	user := model.User{ID: model.UUID(repo.NewUUID()), Name: "u", Email: "effect@test", Role: "member", PasswordHash: &password}
	if err := gdb.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	userID := repo.PGUUID(string(user.ID))
	ws, err := q.CreateWorkspace(ctx, db.CreateWorkspaceParams{Name: "w", Type: "personal", PolarisCatalogName: "w", OwnerUserID: userID})
	if err != nil {
		t.Fatal(err)
	}
	exec, err := q.CreateQueryExecution(ctx, db.CreateQueryExecutionParams{WorkspaceID: ws.ID, UserID: userID, Status: "running", Sql: "SELECT 1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateQueryStatement(ctx, db.CreateQueryStatementParams{ExecutionID: exec.ID, Position: 1, Sql: "SELECT 1", Status: "pending"}); err != nil {
		t.Fatal(err)
	}
	effect := "abc"
	if n, err := q.StartQueryStatement(ctx, db.StartQueryStatementParams{ExecutionID: exec.ID, Position: 1, PolicyEffect: &effect, PolicyScope: []byte("[]")}); err != nil || n != 1 {
		t.Fatalf("start = %d, %v", n, err)
	}
	got, err := q.GetQueryStatementByPosition(ctx, db.GetQueryStatementByPositionParams{ExecutionID: exec.ID, WorkspaceID: ws.ID, Position: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got.PolicyEffect == nil || *got.PolicyEffect != effect {
		t.Fatalf("policy effect = %v, want %q", got.PolicyEffect, effect)
	}
	// An empty scope is stored as one, never as NULL, which reads as unknown.
	if string(got.PolicyScope) != "[]" {
		t.Fatalf("policy scope = %q, want []", got.PolicyScope)
	}
}
