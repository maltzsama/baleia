// Package resultaccess decides who may read the rows a query stored, and
// whether they may still be read. Every reader of stored rows asks it.
package resultaccess

import (
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
)

// Runner reports whether p ran exec, which is who may read its rows and its
// engine error text: a person only their own runs (their agents' included, as
// those ran under their identity), an agent only the runs it created. Neither
// a global admin nor the workspace owner is an exception.
func Runner(p authz.Principal, exec db.QueryExecution) bool {
	if p.IsAgent() {
		return exec.AgentID.Valid && p.AgentID.Valid && exec.AgentID.Bytes == p.AgentID.Bytes
	}
	return exec.UserID.Valid && p.UserID.Valid && exec.UserID.Bytes == p.UserID.Bytes
}
