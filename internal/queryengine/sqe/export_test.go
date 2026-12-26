package sqe

import (
	"time"

	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/sqesql"
)

// AgeScopeResults makes every stored result of e older by d.
func AgeScopeResults(e *Engine, d time.Duration) {
	e.gate.mu.Lock()
	defer e.gate.mu.Unlock()
	for client, r := range e.gate.results {
		r.at = r.at.Add(-d)
		e.gate.results[client] = r
	}
}

// Complete is what a session with this target sends for sql.
func Complete(d queryengine.Dialect, catalog string, schema, scope []string, sql string) (string, error) {
	return (&session{engine: &Engine{dialect: d}, catalog: catalog, schema: schema}).complete(sql, sqesql.Analyze(sql), scope)
}

// SetCancelTimeout shortens how long e waits for the server to take a cancel.
func SetCancelTimeout(e *Engine, d time.Duration) { e.cancelTimeout = d }

// Ended is how a cancel decides that a statement's context is over.
var Ended = ended

// ErrorCodeCount is how many codes of SQE are mapped.
var ErrorCodeCount = len(errorCodes)
