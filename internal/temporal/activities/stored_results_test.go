package activities

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/resultstore"
	"github.com/maltzsama/baleia/internal/storage"
	"github.com/maltzsama/baleia/internal/storage/s3test"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestExecuteScript_StoredResults: with the real result store, a statement that
// finishes leaves one readable encrypted result, and one that fails, times out
// or is cancelled after streaming rows leaves no object and no data key.
func TestExecuteScript_StoredResults(t *testing.T) {
	tests := []struct {
		name   string
		engine *fakeEngine
		params func(*ExecuteScriptParams)
		status string
		stored bool
	}{
		{name: "finished", engine: &fakeEngine{}, status: "finished", stored: true},
		{name: "capped", engine: &fakeEngine{assignID: true, deliver: 5}, status: "finished", stored: true},
		{name: "fails after rows", engine: &fakeEngine{failAfterRows: queryengine.NewError(queryengine.CodeSyntax, "fake", "", "boom")}, status: "failed"},
		{name: "cancelled on the engine after rows", engine: &fakeEngine{failAfterRows: queryengine.NewError(queryengine.CodeCancelled, "fake", "", "killed")}, status: "cancelled"},
		{
			name: "times out after rows", engine: &fakeEngine{beginThenBlock: true, block: time.Minute}, status: "failed",
			params: func(p *ExecuteScriptParams) { p.Timeout = 200 * time.Millisecond },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gdb := testdb.New(t)
			bucket := s3test.New(t)
			s3, err := storage.New(storage.Options{Endpoint: bucket.URL, AccessKey: "a", SecretKey: "s", Bucket: "results", Region: "us-east-1"})
			if err != nil {
				t.Fatal(err)
			}
			keyring, err := crypto.NewResultKeyring("test-encryption-key-0123456789abcdef", "")
			if err != nil {
				t.Fatal(err)
			}
			results := resultstore.New(resultstore.S3(s3), repo.New(gdb), keyring)
			engine := tc.engine
			engine.Engine = testTrino
			cfg := testActivitiesConfig()
			if tc.name == "capped" {
				cfg.ResultMaxRows = 2
			}
			p := scriptParams("SELECT 1")
			if tc.params != nil {
				tc.params(&p)
			}

			r, err := runScript(t, &Activities{dialects: dialect.NewRegistry(), store: newStatementStore(1), engines: engine, results: results, cfg: cfg}, p)
			if err != nil {
				t.Fatal(err)
			}
			o := r.Statements[0]
			if o.Status != tc.status {
				t.Fatalf("outcome = %+v", o)
			}
			var keys int64
			if err := gdb.Model(&model.QueryResultKey{}).Count(&keys).Error; err != nil {
				t.Fatal(err)
			}
			objects := bucket.Keys("results")
			if !tc.stored {
				if len(objects) != 0 || keys != 0 || o.ResultKey != "" || o.ResultBytes != 0 {
					t.Fatalf("left %d objects and %d keys, outcome %+v", len(objects), keys, o)
				}
				return
			}
			if len(objects) != 1 || keys != 1 || objects[0] != o.ResultKey || !strings.HasSuffix(o.ResultKey, ".arrow.enc") {
				t.Fatalf("objects %d, keys %d, outcome %+v", len(objects), keys, o)
			}
			body, err := results.Open(context.Background(), o.ResultKey)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = body.Close() }()
			stored, err := io.ReadAll(body)
			if err != nil || int64(len(stored)) != o.ResultBytes {
				t.Fatalf("ResultBytes = %d, the result holds %d, %v", o.ResultBytes, len(stored), err)
			}
		})
	}
}
