package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/maltzsama/baleia/internal/app"
	"github.com/maltzsama/baleia/internal/bootstrap"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/server"
	"github.com/maltzsama/baleia/internal/storage/s3test"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/temporal/activities"
	"github.com/maltzsama/baleia/internal/testdb"
	"github.com/maltzsama/baleia/internal/workerapp"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
)

const (
	// sourceRows is what the source holds; resultRows fits one record batch of
	// the SQLite engine, which the sorted view and the pages need.
	sourceRows = 20000
	resultRows = 1000
	secretMark = "plaintext-secret-value"
)

// resultsStack is the API and the worker, with their real wiring, over one
// database, a SQLite source and an object store in memory.
type resultsStack struct {
	t      *testing.T
	ctx    context.Context
	base   string
	token  string
	bucket *s3test.Server
	worker *app.Core
	log    *logBuffer

	workspace, engine, user string
	// heartbeats and results are everything the activities hand to Temporal.
	temporal bytes.Buffer
}

func startResultsStack(t *testing.T) *resultsStack {
	t.Helper()
	dsn := testdb.DSN(t)
	port := freePort(t)
	bucket := s3test.New(t)
	root := t.TempDir()
	source, err := sql.Open("sqlite", "file:"+filepath.Join(root, "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }()
	if _, err := source.Exec(fmt.Sprintf(`CREATE TABLE t(id INTEGER PRIMARY KEY, secret TEXT);
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < %d)
		INSERT INTO t SELECT i, '%s-' || i || '-' || hex(zeroblob(200)) FROM n`, sourceRows, secretMark)); err != nil {
		t.Fatal(err)
	}

	for key, value := range map[string]string{
		"TRINO_URL": "", "DATABASE_URL": dsn, "TEMPORAL_HOST": temporalStub(t), "PORT": port,
		"JWT_SECRET":            strings.Repeat("s", config.MinJWTSecretLen),
		"BALEIA_ENCRYPTION_KEY": strings.Repeat("e", config.MinEncryptionKeyLen),
		"BALEIA_DB_MAX_CONNS":   "6", "BALEIA_REDIS_URL": "", "BALEIA_TRINO_PASSWORD": "", "BALEIA_TRINO_CA_FILE": "",
		"BALEIA_DATA_POLICIES": "", "BALEIA_BI_GATEWAY_ADDR": "", "BALEIA_TRACING_ENABLED": "", "BALEIA_DEFAULT_ENGINE_ID": "",
		"BALEIA_SQLITE_ROOT": root, "BALEIA_AGENTS_ENABLED": "true",
		"S3_ENDPOINT": bucket.URL, "S3_BUCKET": "baleia", "S3_REGION": "us-east-1", "S3_ACCESS_KEY": "a", "S3_SECRET_KEY": "b",
		"S3_USE_SSL": "false", "RATE_LIMIT_RPS": "1000000", "RATE_LIMIT_BURST": "1000000",
	} {
		t.Setenv(key, value)
	}
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	log := &logBuffer{}
	logger := slog.New(slog.NewJSONHandler(log, nil))
	before := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(before) })
	ctx, cancel := context.WithCancel(t.Context())

	apiCore, err := app.New(ctx, cfg, app.Options{Service: "api", PoolSize: 6, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(apiCore.Close)
	state := bootstrap.APIState{Store: apiCore.Store, Keyring: apiCore.Keyring, TrinoCA: apiCore.TrinoCA, Connections: apiCore.Connections}
	if err := bootstrap.PrepareAPI(ctx, logger, cfg, state); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(ctx, apiCore)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("api: %v", err)
		}
	})
	s := &resultsStack{t: t, ctx: ctx, base: "http://127.0.0.1:" + port, bucket: bucket, log: log}
	awaitReady(t, s.base+"/readyz")

	s.worker, err = app.New(ctx, cfg, app.Options{Service: "worker", PoolSize: 6, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.worker.Close)
	if _, _, err := workerapp.New(s.worker, cfg, logger, nil); err != nil {
		t.Fatal(err)
	}

	admin := s.api(http.MethodPost, "/api/v1/setup/admin", map[string]any{"name": "Runner", "email": "runner@results.test", "password": "correct-horse-battery-1"}, http.StatusCreated)
	s.token = admin["token"].(string)
	s.user = admin["user"].(map[string]any)["id"].(string)
	s.workspace = s.api(http.MethodPost, "/api/v1/workspaces", map[string]any{"name": "results", "type": "personal"}, http.StatusCreated)["id"].(string)
	s.api(http.MethodPost, "/api/v1/catalog-connections", map[string]any{
		"name": "lite", "type": "sqlite", "access_mode": "direct", "config": map[string]any{"path": "data.db"},
	}, http.StatusCreated)
	engines, err := s.worker.StoreRepo.ListEngines(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range engines {
		if e.Kind == "sqlite" {
			s.engine = e.ID.String()
		}
	}
	if s.engine == "" {
		t.Fatalf("no sqlite engine among %+v", engines)
	}
	return s
}

// api calls the API as the runner and decodes the answer.
func (s *resultsStack) api(method, path string, body any, want int) map[string]any {
	s.t.Helper()
	status, raw, _, err := s.do(method, path, body)
	if err != nil || status != want {
		s.t.Fatalf("%s %s = %d %s %v, want %d", method, path, status, raw, err, want)
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// do returns what a client gets; err is a download that did not complete.
func (s *resultsStack) do(method, path string, body any) (int, []byte, http.Header, error) {
	s.t.Helper()
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(s.ctx, method, s.base+path, in)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	// A connection of its own: an aborted one is not reused.
	resp, err := (&http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, resp.Header, err
}

// run executes one statement as the worker does and returns the execution.
func (s *resultsStack) run(statement string, agent string) (string, activities.StatementOutcome) {
	s.t.Helper()
	q := s.worker.StoreRepo
	var agentID db.UUID
	if agent != "" {
		agentID = repo.PGUUID(agent)
	}
	exec, err := q.CreateQueryExecution(s.ctx, db.CreateQueryExecutionParams{
		WorkspaceID: repo.PGUUID(s.workspace), UserID: repo.PGUUID(s.user), Status: "running", Sql: statement,
		EngineID: repo.PGUUID(s.engine), AgentID: agentID,
	})
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := q.CreateQueryStatement(s.ctx, db.CreateQueryStatementParams{ExecutionID: exec.ID, Position: 1, Sql: statement, Status: "pending"}); err != nil {
		s.t.Fatal(err)
	}
	id := exec.ID.String()
	return id, s.execute(id, statement)
}

// execute runs the script activity of an execution, then completes it.
func (s *resultsStack) execute(id, statement string) activities.StatementOutcome {
	s.t.Helper()
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestActivityEnvironment()
	env.RegisterActivity(activities.ExecuteScript)
	env.RegisterActivity(activities.CompleteExecution)
	env.SetOnActivityHeartbeatListener(func(_ *activity.Info, details converter.EncodedValues) {
		var v any
		if details.Get(&v) == nil {
			b, _ := json.Marshal(v)
			s.temporal.Write(b)
		}
	})
	value, err := env.ExecuteActivity(activities.ExecuteScript, activities.ExecuteScriptParams{
		ExecutionID: id,
		Target:      queryengine.Target{EngineID: repo.PGUUID(s.engine), EngineKind: "sqlite"},
		Identity:    queryengine.Identity{UserID: s.user},
		Statements:  []activities.StatementRef{{Position: 1, SQL: statement}},
		Timeout:     time.Minute,
	})
	if err != nil {
		s.t.Fatal(err)
	}
	var res activities.ExecuteScriptResult
	if err := value.Get(&res); err != nil {
		s.t.Fatal(err)
	}
	b, err := json.Marshal(res)
	if err != nil {
		s.t.Fatal(err)
	}
	s.temporal.Write(b)
	o := res.Statements[0]
	status := "finished"
	if o.Status != "finished" {
		status = "failed"
	}
	if _, err := env.ExecuteActivity(activities.CompleteExecution, activities.CompleteExecutionParams{
		ExecutionID: id, Status: status, RowsReturned: o.RowCount,
	}); err != nil {
		s.t.Fatal(err)
	}
	return o
}

func (s *resultsStack) paths(execution string) map[string]string {
	base := "/api/v1/workspaces/" + s.workspace + "/executions/" + execution
	stmt := base + "/statements/1/results"
	view := "view=" + url.QueryEscape(`{"sort":[{"column":"id","desc":true}]}`)
	return map[string]string{
		"execution": base + "/results",
		"arrow":     stmt,
		"csv":       stmt + "?format=csv",
		"tsv":       stmt + "?format=tsv",
		"jsonl":     stmt + "?format=jsonl",
		"page":      stmt + "?offset=100&limit=5",
		"view page": stmt + "?" + view + "&offset=0&limit=5",
		"view":      stmt + "?" + view,
		"view csv":  stmt + "?" + view + "&format=csv",
	}
}

// ids reads the id column of an Arrow stream or file.
func ids(t *testing.T, data []byte) []int64 {
	t.Helper()
	data = bytes.TrimPrefix(data, []byte("ARROW1\x00\x00"))
	r, err := ipc.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Release()
	var out []int64
	for r.Next() {
		out = append(out, r.RecordBatch().Column(0).(*array.Int64).Int64Values()...)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// check reads every path of a result of n rows.
func (s *resultsStack) check(execution string, n int) {
	s.t.Helper()
	for name, path := range s.paths(execution) {
		status, body, header, err := s.do(http.MethodGet, path, nil)
		if err != nil || status != http.StatusOK {
			s.t.Fatalf("%s = %d %.200s %v", name, status, body, err)
		}
		contentType := header.Get("Content-Type")
		switch name {
		case "execution", "arrow":
			got := ids(s.t, body)
			if contentType != "application/vnd.apache.arrow.file" || len(got) != n || got[n-1] != int64(n) {
				s.t.Errorf("%s: %s, %d rows", name, contentType, len(got))
			}
		case "page", "view page", "view":
			got := ids(s.t, body)
			first, rows := int64(101), 5
			if name != "page" {
				first = int64(n)
			}
			if name == "view" {
				rows = n
			}
			if !strings.Contains(contentType, "arrow") || len(got) != rows || got[0] != first {
				s.t.Errorf("%s: %s, %d rows from %v", name, contentType, len(got), got[:min(len(got), 1)])
			}
		default:
			lines := strings.Count(string(body), "\n")
			want := n + 1
			if name == "jsonl" {
				want = n
			}
			if contentType == "application/octet-stream" || lines != want || !bytes.Contains(body, []byte(secretMark+"-"+strconv.Itoa(n)+"-")) {
				s.t.Errorf("%s: %s, %d lines", name, contentType, lines)
			}
		}
	}
}

// refused asserts that every path answers status with code and no rows.
func (s *resultsStack) refused(execution string, status int, code string) {
	s.t.Helper()
	for name, path := range s.paths(execution) {
		got, body, _, err := s.do(http.MethodGet, path, nil)
		if err != nil || got != status || bytes.Contains(body, []byte(secretMark)) || (code != "" && !bytes.Contains(body, []byte(`"`+code+`"`))) {
			s.t.Errorf("%s = %d %.200s %v, want %d %s", name, got, body, err, status, code)
		}
	}
}

func (s *resultsStack) objects() []string { return s.bucket.Keys("baleia") }

func (s *resultsStack) keys() []model.QueryResultKey {
	s.t.Helper()
	var rows []model.QueryResultKey
	if err := s.worker.Store.Find(&rows).Error; err != nil {
		s.t.Fatal(err)
	}
	return rows
}

// mcp calls a tool as an agent of the runner.
func (s *resultsStack) mcp(token, tool string, args map[string]any) (map[string]any, bool) {
	s.t.Helper()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(s.ctx, &mcpsdk.StreamableClientTransport{
		Endpoint: s.base + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearer(token)},
	}, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	res, err := session.CallTool(s.ctx, &mcpsdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		s.t.Fatal(err)
	}
	out, _ := res.StructuredContent.(map[string]any)
	return out, res.IsError
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// TestStoredResultsEndToEnd: what the worker stores is ciphertext, and every
// way of reading it gives the rows back, or says truthfully why not.
//
//nolint:paralleltest // t.Setenv and the default logger are process-wide.
func TestStoredResultsEndToEnd(t *testing.T) {
	s := startResultsStack(t)
	const all = "SELECT id, secret FROM t WHERE id <= 1000 ORDER BY id"
	agent := s.api(http.MethodPost, "/api/v1/agents", map[string]any{"name": "reader", "workspace_ids": []string{s.workspace}}, http.StatusCreated)["id"].(string)
	agentToken := s.api(http.MethodPost, "/api/v1/agents/"+agent+"/tokens", map[string]any{"name": "t"}, http.StatusCreated)["token"].(string)

	execution, outcome := s.run(all, agent)
	if outcome.Status != "finished" || outcome.RowCount != resultRows || !strings.HasSuffix(outcome.ResultKey, ".arrow.enc") {
		t.Fatalf("outcome = %+v", outcome)
	}
	objects := s.objects()
	if len(objects) != 1 || objects[0] != outcome.ResultKey || len(s.keys()) != 1 {
		t.Fatalf("stored %d objects and %d keys", len(objects), len(s.keys()))
	}
	stored, _ := s.bucket.Object("baleia", outcome.ResultKey)
	if bytes.Contains(stored, []byte(secretMark)) || bytes.Contains(stored, []byte("ARROW1")) || bytes.Contains(stored, []byte("secret")) {
		t.Fatal("the bucket holds plaintext")
	}
	s.check(execution, resultRows)
	// ResultBytes counts the plaintext: what a download holds.
	if _, body, _, _ := s.do(http.MethodGet, s.paths(execution)["arrow"], nil); int64(len(body)) != outcome.ResultBytes || len(stored) <= len(body) {
		t.Errorf("ResultBytes = %d, download %d, object %d", outcome.ResultBytes, len(body), len(stored))
	}
	args := map[string]any{"workspace_id": s.workspace, "execution_id": execution, "limit": 3, "offset": 7}
	got, isError := s.mcp(agentToken, "get_results", args)
	if isError || !strings.Contains(fmt.Sprint(got["rows"]), secretMark+"-8-") {
		t.Fatalf("mcp get_results = %v (error %v)", got, isError)
	}

	t.Run("a result capped by rows is stored and reads", func(t *testing.T) {
		s.t = t
		s.worker.Config.ResultMaxRows = 900
		defer func() { s.worker.Config.ResultMaxRows = sourceRows * 2 }()
		id, o := s.run(all, "")
		if o.Status != "finished" || !o.Truncated || o.RowCount != 900 {
			t.Fatalf("outcome = %+v", o)
		}
		s.check(id, 900)
	})

	t.Run("a statement that fails part way stores nothing", func(t *testing.T) {
		s.t = t
		objects, keys := len(s.objects()), len(s.keys())
		_, o := s.run("SELECT id, CASE WHEN id < 15000 THEN secret ELSE abs(-9223372036854775808) END FROM t ORDER BY id", "")
		if o.Status != "failed" || o.ResultKey != "" || o.ResultBytes != 0 {
			t.Fatalf("outcome = %+v", o)
		}
		if len(s.objects()) != objects || len(s.keys()) != keys {
			t.Errorf("left %d objects and %d keys behind", len(s.objects())-objects, len(s.keys())-keys)
		}
	})

	t.Run("an upload that fails stores nothing", func(t *testing.T) {
		s.t = t
		keys := len(s.keys())
		s.bucket.Deny("baleia")
		defer s.bucket.Allow("baleia")
		_, o := s.run(all, "")
		if o.Status != "failed" || o.ResultKey != "" || len(s.keys()) != keys {
			t.Fatalf("outcome = %+v, %d keys left", o, len(s.keys())-keys)
		}
		if strings.Contains(o.Error, "query-results") {
			t.Errorf("the error names the object: %s", o.Error)
		}
	})

	t.Run("a retry writes its own object", func(t *testing.T) {
		s.t = t
		id, first := s.run(all, "")
		if err := s.worker.Store.Model(&model.QueryStatement{}).Where("execution_id = ?", id).Update("status", "pending").Error; err != nil {
			t.Fatal(err)
		}
		second := s.execute(id, all)
		if second.ResultKey == first.ResultKey || second.Status != "finished" {
			t.Fatalf("attempts: %+v then %+v", first, second)
		}
		s.check(id, resultRows)
	})

	t.Run("a result stored before encryption still reads", func(t *testing.T) {
		s.t = t
		id, o := s.run(all, "")
		_, file, _, _ := s.do(http.MethodGet, s.paths(id)["arrow"], nil)
		legacy := "query-results/" + id + "/1/0.arrow"
		s.bucket.Set("baleia", legacy, file)
		s.repoint(id, o.ResultKey, legacy)
		s.check(id, resultRows)
	})

	t.Run("a result without its key has expired", func(t *testing.T) {
		s.t = t
		id, o := s.run(all, agent)
		s.check(id, resultRows) // the sorted view is now cached
		if err := s.worker.StoreRepo.DeleteResultKeys(s.ctx, []string{o.ResultKey}); err != nil {
			t.Fatal(err)
		}
		s.refused(id, http.StatusNotFound, "results_expired")
		got, isError := s.mcp(agentToken, "get_results", map[string]any{"workspace_id": s.workspace, "execution_id": id})
		if !isError || !strings.Contains(fmt.Sprint(got), "results_expired") {
			t.Errorf("mcp = %v (error %v)", got, isError)
		}
	})

	t.Run("another result's object is never served", func(t *testing.T) {
		s.t = t
		id, o := s.run(all, agent)
		_, other := s.run("SELECT id, secret FROM t WHERE id < 100 ORDER BY id", "")
		swapped, _ := s.bucket.Object("baleia", other.ResultKey)
		s.bucket.Set("baleia", o.ResultKey, swapped)
		s.refused(id, http.StatusInternalServerError, "")
		got, isError := s.mcp(agentToken, "get_results", map[string]any{"workspace_id": s.workspace, "execution_id": id})
		if !isError || strings.Contains(fmt.Sprint(got), secretMark) || strings.Contains(fmt.Sprint(got), "expired") {
			t.Errorf("mcp = %v (error %v)", got, isError)
		}
	})

	t.Run("damage part way cuts the download", func(t *testing.T) {
		s.t = t
		// Many record batches, so that a conversion has written rows by the
		// time it meets the damage.
		id, o := s.run("SELECT id, secret FROM t ORDER BY id", "")
		object, _ := s.bucket.Object("baleia", o.ResultKey)
		damaged := bytes.Clone(object)
		damaged[len(damaged)*3/4] ^= 1
		s.bucket.Set("baleia", o.ResultKey, damaged)
		for _, name := range []string{"execution", "arrow", "csv", "tsv", "jsonl"} {
			status, body, _, err := s.do(http.MethodGet, s.paths(id)[name], nil)
			if err == nil {
				t.Errorf("%s: %d, %d bytes read as a complete download", name, status, len(body))
			}
		}
		// A sorted view reads all of it before answering.
		for _, name := range []string{"view page", "view", "view csv"} {
			status, body, _, err := s.do(http.MethodGet, s.paths(id)[name], nil)
			if err != nil || status != http.StatusInternalServerError || bytes.Contains(body, []byte(secretMark)) {
				t.Errorf("%s = %d %.100s %v", name, status, body, err)
			}
		}
	})

	// Nothing that leaves the processes names a data key, and no log names an
	// object.
	keyring, err := bootstrap.LoadResultKeyring(s.worker.Config)
	if err != nil {
		t.Fatal(err)
	}
	log := strings.Join(s.log.lines(), "\n")
	everything := log + s.temporal.String()
	for _, row := range s.keys() {
		dataKey, err := keyring.Open(string(row.KeyEnc), "query-result:"+string(row.ObjectKey))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{string(row.KeyEnc), string(dataKey), hex.EncodeToString(dataKey), base64.StdEncoding.EncodeToString(dataKey), base64.RawStdEncoding.EncodeToString(dataKey)} {
			if strings.Contains(everything, secret) {
				t.Fatal("a data key left the store")
			}
		}
	}
	if strings.Contains(log, "query-results/") {
		for _, line := range s.log.lines() {
			if strings.Contains(line, "query-results/") {
				t.Errorf("an object key was logged: %s", line)
				break
			}
		}
	}
	if !strings.Contains(s.temporal.String(), ".arrow.enc") {
		t.Error("the activity results were not captured")
	}
}

// repoint makes an execution's statement name another object.
func (s *resultsStack) repoint(execution, from, to string) {
	s.t.Helper()
	sets := model.JSON(`[{"result_index":0,"result_key":"` + to + `","rows":1,"bytes":1,"truncated":false}]`)
	if err := s.worker.Store.Model(&model.QueryStatement{}).Where("execution_id = ?", execution).
		Updates(map[string]any{"result_key": to, "result_sets": sets}).Error; err != nil {
		s.t.Fatal(err)
	}
	if err := s.worker.Store.Model(&model.QueryExecution{}).Where("id = ?", execution).
		Updates(map[string]any{"result_key": to}).Error; err != nil {
		s.t.Fatal(err)
	}
}
