package api

import (
	"context"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/persistence/partitioning"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"
)

// historyFixture is a workspace owned by `owner` with `member` and `stranger`
// as non-owners, plus the catalog/engine/binding the executions ran on.
type historyFixture struct {
	pool     *gorm.DB
	gdb      *gorm.DB
	h        *API
	owner    openapi_types.UUID
	member   openapi_types.UUID
	stranger openapi_types.UUID
	ws       openapi_types.UUID
	engine   openapi_types.UUID
	catalog  openapi_types.UUID
	binding  openapi_types.UUID
}

func newHistoryFixture(t *testing.T) *historyFixture {
	t.Helper()
	pool := testdb.New(t)
	gdb := pool
	q := repo.New(gdb)
	f := &historyFixture{pool: pool, gdb: gdb}
	create := func(row any) {
		t.Helper()
		if err := gdb.Create(row).Error; err != nil {
			t.Fatalf("create %T: %v", row, err)
		}
	}
	openapiID := func(id model.UUID) openapi_types.UUID {
		return openapi_types.UUID(repo.PGUUID(string(id)).Bytes)
	}
	user := func(name, email string) openapi_types.UUID {
		password := "x"
		row := model.User{
			ID: model.UUID(repo.NewUUID()), Name: name, Email: model.Text(email), PasswordHash: &password,
		}
		create(&row)
		return openapiID(row.ID)
	}
	f.owner, f.member, f.stranger = user("owner", "owner@x"), user("member", "member@x"), user("stranger", "stranger@x")
	// A shared workspace: the owner owns the team, the member and the admin are
	// plain team members (the admin gets visibility from their global role).
	owner := model.UUID(f.owner.String())
	team := model.Team{ID: model.UUID(repo.NewUUID()), Name: "team", CreatedBy: owner}
	create(&team)
	for _, m := range []struct {
		user model.UUID
		role model.Text
	}{
		{owner, "owner"}, {model.UUID(f.member.String()), "member"}, {model.UUID(f.stranger.String()), "member"},
	} {
		create(&model.TeamMember{
			ID: model.UUID(repo.NewUUID()), TeamID: team.ID, UserID: m.user, Role: m.role,
		})
	}
	ws := model.Workspace{
		ID: model.UUID(repo.NewUUID()), Name: "w", Type: "shared",
		PolarisCatalogName: "p", OwnerTeamID: &team.ID,
	}
	create(&ws)
	f.ws = openapiID(ws.ID)
	addDefaultSpace(t, gdb, ws.ID)

	conn, err := q.CreateCatalogConnection(context.Background(), db.CreateCatalogConnectionParams{
		ID: repo.PGUUID(repo.NewUUID()), Name: "tri", Type: "trino", Url: "http://t",
	})
	if err != nil {
		t.Fatal(err)
	}
	engine, err := q.CreateEngine(context.Background(), db.CreateEngineParams{
		Name: "trino", Kind: "trino", Class: "federated", ConnectionID: conn.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.engine = openapiID(model.UUID(engine.ID.String()))
	catalog := model.Catalog{
		ID: model.UUID(repo.NewUUID()), ConnectionID: model.UUID(conn.ID.String()),
		Name: "lake", Origin: "native",
	}
	create(&catalog)
	f.catalog = openapiID(catalog.ID)
	binding := model.CatalogBinding{
		ID: model.UUID(repo.NewUUID()), CatalogID: catalog.ID,
		EngineID: model.UUID(engine.ID.String()), EngineCatalogName: "lake_t", Mode: "adopted",
	}
	create(&binding)
	f.binding = openapiID(binding.ID)

	f.h = testAPI(handlerFields{queries: q})
	return f
}

func pgUUID(u openapi_types.UUID) db.UUID {
	return db.UUID{Bytes: u, Valid: u != openapi_types.UUID{}}
}

// addExecution inserts one execution with the fixture's target.
func (f *historyFixture) addExecution(t *testing.T, user openapi_types.UUID, status, sql string, started time.Time) openapi_types.UUID {
	t.Helper()
	rows, duration := int64(10), int64(100)
	engine := model.UUID(f.engine.String())
	catalog := model.UUID(f.catalog.String())
	binding := model.UUID(f.binding.String())
	snapshot := model.JSON(`{}`)
	row := model.QueryExecution{
		ID: model.UUID(repo.NewUUID()), WorkspaceID: model.UUID(f.ws.String()),
		UserID: model.UUID(user.String()), Status: model.Text(status), SQL: sql,
		StartedAt: started, FinishedAt: &started, RowsReturned: &rows, DurationMs: &duration,
		EngineID: &engine, TargetCatalogID: &catalog, TargetBindingID: &binding, TargetSnapshot: &snapshot,
	}
	if err := f.gdb.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	return openapi_types.UUID(repo.PGUUID(string(row.ID)).Bytes)
}

func (f *historyFixture) list(t *testing.T, user string, role string, params ListExecutionsParams) ListExecutions200JSONResponse {
	t.Helper()
	res, err := f.h.ListExecutions(ctxAs(user, role), ListExecutionsRequestObject{Id: f.ws, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	page, ok := res.(ListExecutions200JSONResponse)
	if !ok {
		t.Fatalf("response = %T", res)
	}
	return page
}

func executionIDs(page ListExecutions200JSONResponse) []string {
	out := make([]string, 0, len(page.Data))
	for _, execution := range page.Data {
		out = append(out, execution.Id.String())
	}
	return out
}

// historyBase is noon today: executions are partitioned by day and a store
// provisions partitions from today on, so a fixed past date has no partition to
// land in.
func historyBase() time.Time {
	return partitioning.Daily.Start(time.Now()).Add(12 * time.Hour)
}

func stringPtr(value string) *string { return &value }

func statusPtr(value ListExecutionsParamsStatus) *ListExecutionsParamsStatus { return &value }

func TestHistory_Filters(t *testing.T) {
	t.Parallel()
	f := newHistoryFixture(t)
	base := historyBase()
	first := f.addExecution(t, f.member, "finished", "SELECT a FROM orders", base)
	second := f.addExecution(t, f.member, "failed", "SELECT b FROM customers", base.Add(time.Hour))
	third := f.addExecution(t, f.owner, "finished", "SELECT c FROM revenue", base.Add(2*time.Hour))

	all := f.list(t, f.owner.String(), "member", ListExecutionsParams{})
	if got := executionIDs(all); len(got) != 3 {
		t.Fatalf("no filter: %v", got)
	}

	failed := f.list(t, f.owner.String(), "member", ListExecutionsParams{
		Status: statusPtr(ListExecutionsParamsStatusFailed),
	})
	if got := executionIDs(failed); len(got) != 1 || got[0] != second.String() {
		t.Fatalf("status: %v", got)
	}

	mine := f.list(t, f.owner.String(), "member", ListExecutionsParams{UserId: stringPtr(f.member.String())})
	if got := executionIDs(mine); len(got) != 2 || got[0] != second.String() || got[1] != first.String() {
		t.Fatalf("user: %v", got)
	}

	search := f.list(t, f.owner.String(), "member", ListExecutionsParams{Q: stringPtr("customers")})
	if got := executionIDs(search); len(got) != 1 || got[0] != second.String() {
		t.Fatalf("q: %v", got)
	}

	from := base.Add(30 * time.Minute)
	window := f.list(t, f.owner.String(), "member", ListExecutionsParams{From: &from})
	if got := executionIDs(window); len(got) != 2 || got[0] != third.String() {
		t.Fatalf("from: %v", got)
	}

	to := base.Add(30 * time.Minute)
	window = f.list(t, f.owner.String(), "member", ListExecutionsParams{To: &to})
	if got := executionIDs(window); len(got) != 1 || got[0] != first.String() {
		t.Fatalf("to: %v", got)
	}

	catalogID := f.catalog
	byCatalog := f.list(t, f.owner.String(), "member", ListExecutionsParams{CatalogId: &catalogID})
	if got := executionIDs(byCatalog); len(got) != 3 {
		t.Fatalf("catalog: %v", got)
	}
	engineID := f.engine
	byEngine := f.list(t, f.owner.String(), "member", ListExecutionsParams{EngineId: &engineID})
	if got := executionIDs(byEngine); len(got) != 3 {
		t.Fatalf("engine: %v", got)
	}

	otherCatalog := openapi_types.UUID{0xFF}
	empty := f.list(t, f.owner.String(), "member", ListExecutionsParams{CatalogId: &otherCatalog})
	if got := executionIDs(empty); len(got) != 0 {
		t.Fatalf("unknown catalog: %v", got)
	}
}

func TestHistory_KeysetCursor(t *testing.T) {
	t.Parallel()
	f := newHistoryFixture(t)
	base := historyBase()
	oldest := f.addExecution(t, f.member, "finished", "SELECT 1", base)
	middle := f.addExecution(t, f.member, "finished", "SELECT 2", base.Add(time.Minute))
	newest := f.addExecution(t, f.member, "finished", "SELECT 3", base.Add(2*time.Minute))

	limit := 2
	page := f.list(t, f.member.String(), "member", ListExecutionsParams{Limit: &limit})
	if got := executionIDs(page); len(got) != 2 || got[0] != newest.String() || got[1] != middle.String() {
		t.Fatalf("first page: %v", got)
	}
	if page.NextCursor == nil {
		t.Fatal("expected a next cursor")
	}

	next := f.list(t, f.member.String(), "member", ListExecutionsParams{
		Limit: &limit, Cursor: page.NextCursor,
	})
	if got := executionIDs(next); len(got) != 1 || got[0] != oldest.String() {
		t.Fatalf("second page: %v", got)
	}
	if next.NextCursor != nil {
		t.Fatalf("unexpected next cursor on the last page: %v", *next.NextCursor)
	}
}

func TestHistory_Visibility(t *testing.T) {
	t.Parallel()
	f := newHistoryFixture(t)
	base := historyBase()
	f.addExecution(t, f.member, "finished", "SELECT 1", base)
	f.addExecution(t, f.member, "failed", "SELECT 2", base.Add(time.Minute))
	f.addExecution(t, f.owner, "finished", "SELECT 3", base.Add(2*time.Minute))

	member := executionIDs(f.list(t, f.member.String(), "member", ListExecutionsParams{}))
	if len(member) != 2 {
		t.Fatalf("a member sees only their own: %v", member)
	}

	// A member asking for the owner's rows still gets only their own.
	member = executionIDs(f.list(t, f.member.String(), "member", ListExecutionsParams{
		UserId: stringPtr(f.owner.String()),
	}))
	if len(member) != 2 {
		t.Fatalf("a member cannot widen visibility: %v", member)
	}

	owner := executionIDs(f.list(t, f.owner.String(), "member", ListExecutionsParams{}))
	if len(owner) != 3 {
		t.Fatalf("the owner sees everyone: %v", owner)
	}

	admin := executionIDs(f.list(t, f.stranger.String(), "admin", ListExecutionsParams{}))
	if len(admin) != 3 {
		t.Fatalf("an admin sees everyone: %v", admin)
	}
}

func classPtr(value ListExecutionsParamsClass) *ListExecutionsParamsClass { return &value }

// TestHistory_FiltersByWorkloadClass: the class filter narrows the list and the
// row carries the queue wait (#549).
func TestHistory_FiltersByWorkloadClass(t *testing.T) {
	t.Parallel()
	f := newHistoryFixture(t)
	base := historyBase()
	f.addExecution(t, f.member, "finished", "SELECT 1", base)
	heavy := f.addExecution(t, f.member, "finished", "SELECT 2", base.Add(time.Minute))
	at := base.Add(time.Minute)
	if err := f.gdb.Model(&model.QueryExecution{}).Where("id = ?", heavy.String()).
		Updates(map[string]any{
			"queue_class": "heavy", "queue_reason": "rule:x",
			"queued_at": at, "admitted_at": at, "queue_wait_ms": 1500,
		}).Error; err != nil {
		t.Fatal(err)
	}

	page := f.list(t, f.owner.String(), "member", ListExecutionsParams{
		Class: classPtr(ListExecutionsParamsClassHeavy),
	})
	if got := executionIDs(page); len(got) != 1 || got[0] != heavy.String() {
		t.Fatalf("class filter = %v, want just the heavy run", got)
	}
	queue := page.Data[0].Queue
	if queue == nil || queue.Class != ExecutionQueueClassHeavy || queue.WaitMs != 1500 {
		t.Fatalf("queue = %+v, want heavy with a 1500 ms wait", queue)
	}
	if queue.Reason == nil || *queue.Reason != "rule:x" {
		t.Fatalf("queue reason = %v, want rule:x", queue.Reason)
	}
}

// TestHistory_RejectsUnknownClass: the class filter only accepts the closed
// enum; a bogus value is a validation error, not an empty page (#589).
func TestHistory_RejectsUnknownClass(t *testing.T) {
	t.Parallel()
	f := newHistoryFixture(t)
	resp, err := f.h.ListExecutions(ctxAs(f.owner.String(), "member"), ListExecutionsRequestObject{
		Id:     f.ws,
		Params: ListExecutionsParams{Class: classPtr(ListExecutionsParamsClass("bogus"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.(ListExecutions422JSONResponse); !ok {
		t.Fatalf("response = %T, want 422", resp)
	}
}

// TestHistory_ByTable (#1210): the history of one table lists the executions
// whose statements referenced it, as each person's history rules allow; a table
// the workspace was not granted is not found.
func TestHistory_ByTable(t *testing.T) {
	t.Parallel()
	f := newHistoryFixture(t)
	q := repo.New(f.gdb)
	ctx := context.Background()
	catalog := model.UUID(f.catalog.String())
	if err := f.gdb.Create(&model.WorkspaceCatalogGrant{
		WorkspaceID: model.UUID(f.ws.String()), CatalogID: catalog, GrantedBy: model.UUID(f.owner.String()),
	}).Error; err != nil {
		t.Fatal(err)
	}
	table, err := q.UpsertMetadataTable(ctx, db.UpsertMetadataTableParams{
		CatalogID: pgUUID(f.catalog), Namespace: []string{"sales"}, Name: "orders", Kind: "table",
		Fingerprint: "fp", Properties: []byte(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	reference := func(execution openapi_types.UUID, tableName string) {
		t.Helper()
		stmt, err := q.CreateQueryStatement(ctx, db.CreateQueryStatementParams{ExecutionID: pgUUID(execution), Position: 1, Sql: "select 1", Status: "finished"})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.InsertStatementReference(ctx, db.InsertStatementReferenceParams{
			StatementID: stmt.ID, WorkspaceID: pgUUID(f.ws), CatalogID: pgUUID(f.catalog),
			Namespace: "sales", TableName: tableName, Alias: "t", Kind: "read",
		}); err != nil {
			t.Fatal(err)
		}
	}
	base := historyBase()
	mine := f.addExecution(t, f.member, "finished", "SELECT * FROM sales.orders", base)
	theirs := f.addExecution(t, f.owner, "finished", "SELECT * FROM sales.orders", base.Add(time.Hour))
	other := f.addExecution(t, f.owner, "finished", "SELECT * FROM sales.customers", base.Add(2*time.Hour))
	f.addExecution(t, f.owner, "finished", "SELECT 'sales.orders'", base.Add(3*time.Hour))
	reference(mine, "orders")
	reference(theirs, "orders")
	reference(other, "customers")

	byTable := ListExecutionsParams{TableId: (*openapi_types.UUID)(&table.ID.Bytes)}
	if got := executionIDs(f.list(t, f.owner.String(), "member", byTable)); len(got) != 2 || got[0] != theirs.String() || got[1] != mine.String() {
		t.Fatalf("the owner's history of the table = %v, want [%v %v]", got, theirs, mine)
	}
	// A member sees only their own runs, as in the whole history.
	if got := executionIDs(f.list(t, f.member.String(), "member", byTable)); len(got) != 1 || got[0] != mine.String() {
		t.Fatalf("a member's history of the table = %v, want [%v]", got, mine)
	}

	// Not found: a table that does not exist, and one of a catalog the workspace was not granted.
	for name, id := range map[string]openapi_types.UUID{
		"unknown":   openapi_types.UUID(repo.PGUUID(repo.NewUUID()).Bytes),
		"ungranted": f.ungrantedTable(t, q),
	} {
		resp, err := f.h.ListExecutions(ctxAs(f.owner.String(), "member"), ListExecutionsRequestObject{Id: f.ws, Params: ListExecutionsParams{TableId: &id}})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := resp.(ListExecutions404JSONResponse); !ok {
			t.Errorf("%s table: response = %T, want 404", name, resp)
		}
	}
}

// ungrantedTable stores a table of a catalog the fixture's workspace has no grant on.
func (f *historyFixture) ungrantedTable(t *testing.T, q *repo.Repo) openapi_types.UUID {
	t.Helper()
	conn, err := q.CreateCatalogConnection(context.Background(), db.CreateCatalogConnectionParams{
		ID: repo.PGUUID(repo.NewUUID()), Name: "other", Type: "trino", Url: "http://o",
	})
	if err != nil {
		t.Fatal(err)
	}
	catalog := model.Catalog{ID: model.UUID(repo.NewUUID()), ConnectionID: model.UUID(conn.ID.String()), Name: "private", Origin: "native"}
	if err := f.gdb.Create(&catalog).Error; err != nil {
		t.Fatal(err)
	}
	table, err := q.UpsertMetadataTable(context.Background(), db.UpsertMetadataTableParams{
		CatalogID: repo.PGUUID(string(catalog.ID)), Namespace: []string{"sales"}, Name: "orders", Kind: "table",
		Fingerprint: "fp", Properties: []byte(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return openapi_types.UUID(table.ID.Bytes)
}
