package server

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
)

type wsExecution struct {
	wsStore
	row db.QueryExecution
}

func (s wsExecution) GetQueryExecutionByIDAndWorkspace(context.Context, db.GetQueryExecutionByIDAndWorkspaceParams) (db.QueryExecution, error) {
	return s.row, nil
}

// The stream tells who ran the execution, which is who gets its error text.
func TestWsQuerierCarriesTheRunner(t *testing.T) {
	t.Parallel()
	runner := db.UUID{Bytes: uuid.New(), Valid: true}
	got, err := wsQuerier{q: wsExecution{row: db.QueryExecution{UserID: runner}}}.GetQueryExecutionByIDAndWorkspace(context.Background(), db.UUID{}, db.UUID{})
	if err != nil || got.UserID != runner {
		t.Fatalf("UserID = %v, %v", got.UserID, err)
	}
}
