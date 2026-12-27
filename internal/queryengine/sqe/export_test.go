package sqe

import (
	"time"

	"github.com/maltzsama/baleia/internal/queryengine"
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
	return (&session{engine: &Engine{dialect: d}, catalog: catalog, schema: schema}).complete(sql, scope)
}
