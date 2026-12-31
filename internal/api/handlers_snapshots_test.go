package api

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/fake"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

const maxSnapshotID = "9223372036854775807" // beyond a float's 2^53

// snapshotReads records what the handlers ask the engine and answers from a script.
type snapshotReads struct {
	mu    sync.Mutex
	sql   []string
	specs []queryengine.SessionSpec
	// answer maps a statement to its rows; err fails every read.
	answer func(sql string) [][]string
	err    error
}

func (r *snapshotReads) read(_ context.Context, _ queryengine.Engine, spec queryengine.SessionSpec, sql string, _ int64) ([][]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sql = append(r.sql, sql)
	r.specs = append(r.specs, spec)
	if r.err != nil {
		return nil, r.err
	}
	return r.answer(sql), nil
}

func (r *snapshotReads) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sql)
}

// snapshotFixture is the metadata fixture with a Trino engine whose reads are scripted.
type snapshotFixture struct {
	*metaFixture
	reads *snapshotReads
}

func newSnapshotFixture(t *testing.T) *snapshotFixture {
	t.Helper()
	f := &snapshotFixture{metaFixture: newMetaFixture(t), reads: &snapshotReads{}}
	// Table health, and so snapshots, cover the enabled source catalogs.
	var cluster model.TrinoCluster
	if err := f.gdb.Order("name").First(&cluster).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Model(&model.Catalog{}).Where("id = ?", model.UUID(f.lake.String())).Updates(map[string]any{
		"origin": "source", "trino_catalog_name": "lake_c", "cluster_id": cluster.ID,
		"warehouse": "wh", "connector": "iceberg",
	}).Error; err != nil {
		t.Fatal(err)
	}
	f.reads.answer = func(sql string) [][]string {
		if strings.Contains(sql, "$refs") {
			return [][]string{{"main", "BRANCH", "30"}, {"audit", "BRANCH", "20"}, {"v1", "TAG", "20"}}
		}
		return [][]string{
			{"30", "1800000003000", "append", "20", `{"added-data-files":"2","total-files-size":"2048","added-records":"1000","total-records":"90000","trino_query_id":"q1","engine-version":"x"}`},
			{"20", "1800000002000", "overwrite", "", `{"deleted-data-files":"1"}`},
			{maxSnapshotID, "1800000001000", "append", "", `{}`},
		}
	}
	f.h = testAPI(handlerFields{
		connections: testRegistry(t), dialects: dialect.NewRegistry(), queries: repo.New(f.gdb),
		store: f.gdb, tx: storeTx{db: f.pool}, engines: testEngines(),
	})
	f.h.rowReader = f.reads.read
	return f
}

func (f *snapshotFixture) list(t *testing.T, user string, params ListTableSnapshotsParams) ListTableSnapshotsResponseObject {
	t.Helper()
	res, err := f.h.ListTableSnapshots(f.as(user), ListTableSnapshotsRequestObject{Id: f.ws, TableId: f.orders, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *snapshotFixture) query(t *testing.T, user, snapshot string) GetTableSnapshotQueryResponseObject {
	t.Helper()
	res, err := f.h.GetTableSnapshotQuery(f.as(user), GetTableSnapshotQueryRequestObject{Id: f.ws, TableId: f.orders, SnapshotId: snapshot})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestListTableSnapshots_Supported(t *testing.T) {
	t.Parallel()
	f := newSnapshotFixture(t)
	res := f.list(t, f.owner, ListTableSnapshotsParams{})
	page, ok := res.(ListTableSnapshots200JSONResponse)
	if !ok {
		t.Fatalf("response = %T, want 200", res)
	}
	if len(page.Data) != 3 || page.NextCursor != nil {
		t.Fatalf("snapshots = %d, next %v; want 3 and no next page", len(page.Data), page.NextCursor)
	}
	first := page.Data[0]
	if first.SnapshotId != "30" || !first.Current || first.Operation == nil || *first.Operation != "append" ||
		first.ParentSnapshotId == nil || *first.ParentSnapshotId != "20" || first.CommittedAt.UnixMilli() != 1800000003000 {
		t.Errorf("first snapshot = %+v", first)
	}
	if len(first.Refs) != 1 || first.Refs[0].Name != "main" || first.Refs[0].Type != Branch {
		t.Errorf("refs of the current snapshot = %+v", first.Refs)
	}
	// A snapshot with a branch and a tag shows both, and is not the current one.
	second := page.Data[1]
	if second.Current || len(second.Refs) != 2 {
		t.Errorf("second snapshot = %+v", second)
	}
	// The 64-bit id keeps every digit.
	if page.Data[2].SnapshotId != maxSnapshotID {
		t.Errorf("snapshot id = %q, want %s", page.Data[2].SnapshotId, maxSnapshotID)
	}
	// The summary keeps file counts and sizes: never record counts, engine or query ids.
	if got := first.Summary; len(got) != 2 || got["added-data-files"] != "2" || got["total-files-size"] != "2048" {
		t.Errorf("summary = %v", got)
	}
	if page.BindingId == nil || *page.BindingId != f.binding {
		t.Errorf("binding = %v, want %v", page.BindingId, f.binding)
	}

	// The reads ran as the caller, read-only, inside the workspace's catalog scope.
	if len(f.reads.specs) != 2 {
		t.Fatalf("reads = %d, want 2 (snapshots and refs)", len(f.reads.specs))
	}
	// The refs are cut in the statement itself, so a table with more than the
	// bound still lists its snapshots.
	if !strings.Contains(f.reads.sql[1], "$refs") || !strings.Contains(f.reads.sql[1], "rn <= 1000") {
		t.Errorf("refs statement = %s", f.reads.sql[1])
	}
	spec := f.reads.specs[0]
	if !spec.ReadOnly || spec.Identity.UserID == "" || spec.Identity.Principal != f.owner || spec.AllowedCatalogsSource == nil {
		t.Errorf("session spec = %+v", spec)
	}
	if !strings.Contains(f.reads.sql[0], `"lake_t"."sales"."orders$snapshots"`) || !strings.Contains(f.reads.sql[0], "rn <= 26") {
		t.Errorf("snapshots statement = %s", f.reads.sql[0])
	}
}

func TestListTableSnapshots_Paging(t *testing.T) {
	t.Parallel()
	f := newSnapshotFixture(t)
	limit := 2
	res := f.list(t, f.owner, ListTableSnapshotsParams{Limit: &limit})
	page, ok := res.(ListTableSnapshots200JSONResponse)
	if !ok {
		t.Fatalf("first page = %+v", res)
	}
	if len(page.Data) != 2 || page.NextCursor == nil {
		t.Fatalf("first page = %d snapshots, next %v", len(page.Data), page.NextCursor)
	}
	if !strings.Contains(f.reads.sql[0], "rn <= 3") {
		t.Errorf("a page of 2 reads one more to know there is a next: %s", f.reads.sql[0])
	}

	// The cursor names the last snapshot shown: the next read starts after it.
	f.list(t, f.owner, ListTableSnapshotsParams{Limit: &limit, Cursor: page.NextCursor})
	next := f.reads.sql[2]
	if !strings.Contains(next, "< 1800000002000") || !strings.Contains(next, "snapshot_id < 20") {
		t.Errorf("next page statement = %s", next)
	}

	// A cursor of nobody's making is refused before anything is read.
	reads := f.reads.count()
	bad := "not-a-cursor"
	if _, ok := f.list(t, f.owner, ListTableSnapshotsParams{Cursor: &bad}).(ListTableSnapshots422JSONResponse); !ok {
		t.Error("a malformed cursor was accepted")
	}
	if f.reads.count() != reads {
		t.Error("a malformed cursor reached the engine")
	}
}

func TestListTableSnapshots_NotVisible(t *testing.T) {
	t.Parallel()
	f := newSnapshotFixture(t)
	// A stranger's workspace does not see the owner's.
	if _, ok := f.list(t, f.stranger, ListTableSnapshotsParams{}).(ListTableSnapshots404JSONResponse); !ok {
		t.Error("a stranger read the snapshots of another workspace")
	}
	// A table of a catalog the workspace was not granted is not found.
	res, err := f.h.ListTableSnapshots(f.as(f.owner), ListTableSnapshotsRequestObject{Id: f.ws, TableId: f.otherTable})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(ListTableSnapshots404JSONResponse); !ok {
		t.Errorf("ungranted table: %T, want 404", res)
	}
	// A binding of another catalog does not answer for this table.
	other := openapi_types.UUID(uuid.New())
	if _, ok := f.list(t, f.owner, ListTableSnapshotsParams{BindingId: &other}).(ListTableSnapshots404JSONResponse); !ok {
		t.Error("an unknown binding was accepted")
	}
	if f.reads.count() != 0 {
		t.Errorf("the engine was read %d times for requests that must not reach it", f.reads.count())
	}
}

func TestListTableSnapshots_Denied(t *testing.T) {
	t.Parallel()
	f := newSnapshotFixture(t)
	f.reads.err = queryengine.NewError(queryengine.CodePermission, "trino", "PERMISSION_DENIED", "Access Denied: Cannot select from table lake_t.sales.orders$snapshots")
	res, ok := f.list(t, f.owner, ListTableSnapshotsParams{}).(ListTableSnapshots422JSONResponse)
	if !ok {
		t.Fatalf("a denied read answered %T, want 422", res)
	}
	if res.Code != ErrorCodePermissionDenied {
		t.Errorf("code = %q, want permission_denied", res.Code)
	}
	// The engine's own message never crosses the boundary.
	if strings.Contains(res.Message, "Access Denied") || strings.Contains(res.Message, "lake_t") {
		t.Errorf("message leaks the engine's: %q", res.Message)
	}
	if _, ok := f.query(t, f.owner, "30").(GetTableSnapshotQuery422JSONResponse); !ok {
		t.Error("a denied lookup opened a query")
	}
	f.reads.err = queryengine.NewUserTokenError(queryengine.CodeUserTokenExpired, "sqe")
	if res, ok := f.list(t, f.owner, ListTableSnapshotsParams{}).(ListTableSnapshots422JSONResponse); !ok || res.Code != ErrorCodeUserTokenExpired {
		t.Errorf("a refused token answered %+v, want 422 user_token_expired", res)
	}
}

func TestListTableSnapshots_Unsupported(t *testing.T) {
	t.Parallel()
	t.Run("an engine without snapshots", func(t *testing.T) {
		t.Parallel()
		f := newSnapshotFixture(t)
		f.h = testAPI(handlerFields{
			connections: testRegistry(t), dialects: dialect.NewRegistry(), queries: repo.New(f.gdb),
			store: f.gdb, tx: storeTx{db: f.pool}, engines: fixedEngines{fake.New(fake.Options{})},
		})
		f.h.rowReader = f.reads.read
		res, ok := f.list(t, f.owner, ListTableSnapshotsParams{}).(ListTableSnapshots422JSONResponse)
		if !ok || res.Code != ErrorCodeNotSupported {
			t.Fatalf("response = %+v, want 422 not_supported", res)
		}
		if f.reads.count() != 0 {
			t.Error("an engine that cannot read snapshots was asked to")
		}
	})
	t.Run("a table that is not Iceberg", func(t *testing.T) {
		t.Parallel()
		f := newSnapshotFixture(t)
		plain := f.plainTable(t)
		res, err := f.h.ListTableSnapshots(f.as(f.owner), ListTableSnapshotsRequestObject{Id: f.ws, TableId: plain})
		if err != nil {
			t.Fatal(err)
		}
		got, ok := res.(ListTableSnapshots422JSONResponse)
		if !ok || got.Code != ErrorCodeNotSupported {
			t.Fatalf("response = %+v, want 422 not_supported", res)
		}
		if f.reads.count() != 0 {
			t.Error("a table that is not Iceberg was read")
		}
	})
	t.Run("a table the engine has no snapshot log for", func(t *testing.T) {
		t.Parallel()
		f := newSnapshotFixture(t)
		f.reads.err = queryengine.NewError(queryengine.CodeNotFound, "trino", "TABLE_NOT_FOUND", "no $snapshots")
		res, ok := f.list(t, f.owner, ListTableSnapshotsParams{}).(ListTableSnapshots422JSONResponse)
		if !ok || res.Code != ErrorCodeNotSupported {
			t.Fatalf("response = %+v, want 422 not_supported", res)
		}
	})
}

// plainTable is a granted table of a catalog that is not Iceberg, bound to the same engine.
func (f *snapshotFixture) plainTable(t *testing.T) openapi_types.UUID {
	t.Helper()
	q := repo.New(f.gdb)
	create := func(row any) {
		t.Helper()
		if err := f.gdb.Create(row).Error; err != nil {
			t.Fatalf("create %T: %v", row, err)
		}
	}
	var binding model.CatalogBinding
	if err := f.gdb.First(&binding, "id = ?", model.UUID(f.binding.String())).Error; err != nil {
		t.Fatal(err)
	}
	conn := model.CatalogConnection{ID: model.UUID(repo.NewUUID()), Name: "pg", Type: "postgresql", URL: "postgres://x"}
	create(&conn)
	catalog := model.Catalog{ID: model.UUID(repo.NewUUID()), ConnectionID: conn.ID, Name: "pgcat", Origin: "native"}
	create(&catalog)
	create(&model.CatalogBinding{
		ID: model.UUID(repo.NewUUID()), CatalogID: catalog.ID, EngineID: binding.EngineID,
		EngineCatalogName: "pg_t", Mode: "adopted",
	})
	if _, err := q.UpsertWorkspaceCatalogGrant(context.Background(), db.UpsertWorkspaceCatalogGrantParams{
		WorkspaceID: repo.PGUUID(f.ws.String()), CatalogID: repo.PGUUID(string(catalog.ID)), GrantedBy: repo.PGUUID(f.owner),
	}); err != nil {
		t.Fatal(err)
	}
	table := model.MetadataTable{
		ID: model.UUID(repo.NewUUID()), CatalogID: catalog.ID, Namespace: model.StringArray{"public"}, Name: "t",
		Kind: "table", Fingerprint: "f", LastSeenAt: time.Now(), LastChangedAt: time.Now(),
	}
	create(&table)
	return openapi_types.UUID(repo.PGUUID(string(table.ID)).Bytes)
}

func TestGetTableSnapshotQuery(t *testing.T) {
	t.Parallel()
	f := newSnapshotFixture(t)
	f.reads.answer = func(sql string) [][]string {
		return [][]string{{maxSnapshotID, "1800000001000", "append", "", `{}`}}
	}
	res, ok := f.query(t, f.owner, maxSnapshotID).(GetTableSnapshotQuery200JSONResponse)
	if !ok {
		t.Fatalf("response = %T, want 200", res)
	}
	if want := "SELECT *\nFROM \"lake_t\".\"sales\".\"orders\" FOR VERSION AS OF " + maxSnapshotID; res.Sql != want {
		t.Errorf("sql = %q, want %q", res.Sql, want)
	}
	if res.SnapshotId != maxSnapshotID || res.BindingId != f.binding {
		t.Errorf("response = %+v", res)
	}
	// Opening the query only looked the snapshot up: the table was never read.
	if f.reads.count() != 1 || !strings.Contains(f.reads.sql[0], "$snapshots") || strings.Contains(f.reads.sql[0], "FOR VERSION") {
		t.Errorf("reads = %v", f.reads.sql)
	}
	if !strings.Contains(f.reads.sql[0], "snapshot_id = "+maxSnapshotID) {
		t.Errorf("the lookup is not by id: %s", f.reads.sql[0])
	}
}

// A path id that parses but is not canonical answers in the canonical form,
// the one the list and the SQL use.
func TestGetTableSnapshotQuery_CanonicalID(t *testing.T) {
	t.Parallel()
	f := newSnapshotFixture(t)
	f.reads.answer = func(string) [][]string { return [][]string{{"5", "1800000001000", "append", "", `{}`}} }
	res, ok := f.query(t, f.owner, "+005").(GetTableSnapshotQuery200JSONResponse)
	if !ok {
		t.Fatalf("response = %T, want 200", res)
	}
	if res.SnapshotId != "5" || !strings.HasSuffix(res.Sql, "FOR VERSION AS OF 5") {
		t.Errorf("response = %+v", res)
	}
}

func TestGetTableSnapshotQuery_Expired(t *testing.T) {
	t.Parallel()
	f := newSnapshotFixture(t)
	f.reads.answer = func(string) [][]string { return nil }
	res, ok := f.query(t, f.owner, "30").(GetTableSnapshotQuery404JSONResponse)
	if !ok {
		t.Fatalf("response = %T, want 404", res)
	}
	if res.Code != ErrorCodeSnapshotExpired {
		t.Errorf("code = %q, want snapshot_expired", res.Code)
	}
}

func TestGetTableSnapshotQuery_Refused(t *testing.T) {
	t.Parallel()
	f := newSnapshotFixture(t)
	if _, ok := f.query(t, f.owner, "not-a-number").(GetTableSnapshotQuery422JSONResponse); !ok {
		t.Error("a snapshot id that is not a number was accepted")
	}
	if _, ok := f.query(t, f.stranger, "30").(GetTableSnapshotQuery404JSONResponse); !ok {
		t.Error("a stranger opened a query on another workspace's table")
	}
	f.reads.err = errors.New("boom")
	if res, ok := f.query(t, f.owner, "30").(GetTableSnapshotQuery422JSONResponse); !ok || res.Code != ErrorCodeEngineError {
		t.Errorf("an engine failure answered %+v, want 422 engine_error", res)
	}
}

func TestSnapshotCursor(t *testing.T) {
	t.Parallel()
	key := queryengine.IcebergSnapshotKey{CommittedMs: 1800000000123, SnapshotID: 9223372036854775807}
	got, ok := decodeSnapshotCursor(*encodeSnapshotCursor(key))
	if !ok || got != key {
		t.Errorf("round trip = %+v %v, want %+v", got, ok, key)
	}
	for _, bad := range []string{"", "***", "bm8", "YTpi"} {
		if _, ok := decodeSnapshotCursor(bad); ok {
			t.Errorf("cursor %q was accepted", bad)
		}
	}
}
