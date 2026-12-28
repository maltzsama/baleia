package sqlref

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	"gorm.io/gorm"
)

// seedStatement stores a finished execution with one statement through the
// GORM store, as production does.
func seedStatement(t *testing.T, statement string) (*repo.Repo, *gorm.DB, db.UUID, db.UUID) {
	t.Helper()
	pool := testdb.New(t)
	ctx := context.Background()
	gdb := pool
	q := repo.New(gdb)

	uid := uuid.New()
	userID := db.UUID{Bytes: uid, Valid: true}
	password := "x"
	if err := gdb.Create(&model.User{
		ID: model.UUID(uid.String()), Name: "u", Email: "u@x", PasswordHash: &password,
	}).Error; err != nil {
		t.Fatal(err)
	}
	ws, err := q.CreateWorkspace(ctx, db.CreateWorkspaceParams{
		Name: "w", Type: "personal", PolarisCatalogName: "p", OwnerUserID: userID,
	})
	if err != nil {
		t.Fatal(err)
	}
	exec, err := q.CreateQueryExecution(ctx, db.CreateQueryExecutionParams{
		WorkspaceID: ws.ID, UserID: userID, Status: "finished", Sql: "SELECT 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := q.CreateQueryStatement(ctx, db.CreateQueryStatementParams{
		ExecutionID: exec.ID, Position: 1, Sql: statement, Status: "finished",
	})
	if err != nil {
		t.Fatal(err)
	}
	return q, gdb, ws.ID, stmt.ID
}

// TestPersistIsIdempotent: re-running Persist replaces the statement's rows
// instead of duplicating them (#538).
func TestPersistIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const statement = `SELECT * FROM orders o JOIN customers c ON o.customer_id = c.id`
	q, gdb, wsID, stmtID := seedStatement(t, statement)

	for i := 0; i < 2; i++ {
		if err := Persist(ctx, q, stmtID, wsID, db.UUID{}, "sales", statement); err != nil {
			t.Fatalf("Persist %d: %v", i, err)
		}
	}
	var refs, joins int64
	if err := gdb.Model(&model.StatementReference{}).Where("statement_id = ?", stmtID).Count(&refs).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Model(&model.StatementJoin{}).Where("statement_id = ?", stmtID).Count(&joins).Error; err != nil {
		t.Fatal(err)
	}
	if refs != 2 || joins != 1 {
		t.Fatalf("refs=%d joins=%d, want 2 and 1", refs, joins)
	}
}

// TestPersistUnparsableWritesNothing: a statement the extractor cannot read
// stores no rows, and an old row is cleared.
func TestPersistUnparsableWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, gdb, wsID, stmtID := seedStatement(t, "SELECT 1")

	if err := Persist(ctx, q, stmtID, wsID, db.UUID{}, "sales", "SELECT * FROM orders"); err != nil {
		t.Fatal(err)
	}
	if err := Persist(ctx, q, stmtID, wsID, db.UUID{}, "sales", "SELECT FROM ((("); err != nil {
		t.Fatal(err)
	}
	var refs int64
	if err := gdb.Model(&model.StatementReference{}).Where("statement_id = ?", stmtID).Count(&refs).Error; err != nil {
		t.Fatal(err)
	}
	if refs != 0 {
		t.Fatalf("refs=%d, want 0", refs)
	}
}

// TestPersistColumns: the physical columns a statement reads are stored,
// resolved to their table and default schema (#625).
func TestPersistColumns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const statement = `SELECT o.id, o.name FROM orders o WHERE o.id > 1`
	q, gdb, wsID, stmtID := seedStatement(t, statement)

	if err := Persist(ctx, q, stmtID, wsID, db.UUID{}, "sales", statement); err != nil {
		t.Fatal(err)
	}
	var columns []model.StatementColumn
	if err := gdb.Where("statement_id = ?", stmtID).Order("column_name").Find(&columns).Error; err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(columns))
	for _, c := range columns {
		got = append(got, string(c.Namespace)+"."+string(c.TableNameValue)+"."+string(c.ColumnName))
	}
	want := []string{"sales.orders.id", "sales.orders.name"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("columns = %v, want %v", got, want)
	}
}

// TestPersistStoresTheCatalogOfEachName: a name points at the catalog it says,
// or at the one the session is on, and one of an unknown catalog is not stored
// (#1522).
func TestPersistStoresTheCatalogOfEachName(t *testing.T) {
	t.Parallel()
	id := func(b byte) db.UUID { return db.UUID{Bytes: [16]byte{b}, Valid: true} }
	catalogs := map[string]db.UUID{"lake": id(1), "vault": id(2)}
	started := Target{CatalogID: id(1), Schema: "s", Catalogs: catalogs}
	moved := Target{CatalogID: id(1), Schema: "x", Catalog: "vault", Catalogs: catalogs}
	lost := Target{CatalogID: id(1), Schema: "x", Catalog: "gone", Catalogs: catalogs}
	for _, tt := range []struct {
		name   string
		target Target
		sql    string
		want   []string
	}{
		{"where it started", started, "SELECT t.a FROM t", []string{"1 s.t", "1 s.t.a"}},
		{"after a USE", moved, "SELECT t.a FROM t", []string{"2 x.t", "2 x.t.a"}},
		{"with its catalog", started, "SELECT t.a FROM vault.y.t t", []string{"2 y.t", "2 y.t.a"}},
		{"back with its catalog", moved, "SELECT t.a FROM lake.y.t t", []string{"1 y.t", "1 y.t.a"}},
		{"two catalogs", started, "SELECT a.k, b.v FROM t a JOIN vault.s.t b ON a.k = b.k", []string{"1 s.t", "2 s.t", "1 s.t.k", "2 s.t.v", "2 s.t.k"}},
		{"unknown catalog", started, "SELECT t.a FROM gone.y.t t", nil},
		{"after a USE of an unknown catalog", lost, "SELECT t.a FROM t", nil},
		{"catalogs not known", Target{CatalogID: id(1), Schema: "s"}, "SELECT t.a FROM vault.y.t t", []string{"1 y.t", "1 y.t.a"}},
	} {
		for _, name := range []string{dialect.Trino, dialect.SQE} {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				var got recorded
				if err := PersistWithDialect(context.Background(), &got, id(9), tt.target, dialect.NewRegistry().MustGet(name), tt.sql); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual([]string(got), tt.want) {
					t.Errorf("stored %q, want %q", got, tt.want)
				}
			})
		}
	}
}

// recorded keeps what a Persist inserts, each with the first byte of its catalog.
type recorded []string

func (*recorded) DeleteStatementReferences(context.Context, db.UUID) error { return nil }
func (*recorded) DeleteStatementJoins(context.Context, db.UUID) error      { return nil }
func (*recorded) DeleteStatementColumns(context.Context, db.UUID) error    { return nil }

func (*recorded) InsertStatementJoin(context.Context, db.InsertStatementJoinParams) error { return nil }

func (r *recorded) InsertStatementReference(_ context.Context, p db.InsertStatementReferenceParams) error {
	*r = append(*r, fmt.Sprintf("%d %s.%s", p.CatalogID.Bytes[0], p.Namespace, p.TableName))
	return nil
}

func (r *recorded) InsertStatementColumn(_ context.Context, p db.InsertStatementColumnParams) error {
	*r = append(*r, fmt.Sprintf("%d %s.%s.%s", p.CatalogID.Bytes[0], p.Namespace, p.TableName, p.ColumnName))
	return nil
}
