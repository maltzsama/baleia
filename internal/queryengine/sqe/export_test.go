package sqe

import "time"

// AgeScopeResults makes every stored result of e older by d.
func AgeScopeResults(e *Engine, d time.Duration) {
	e.gate.mu.Lock()
	defer e.gate.mu.Unlock()
	for client, r := range e.gate.results {
		r.at = r.at.Add(-d)
		e.gate.results[client] = r
	}
}
