package sqe

import (
	"fmt"
	"slices"
	"strings"

	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/sqesql"
)

// checkShow refuses a SHOW that names a catalog outside scope. SQE answers
// some of them for its default catalog, when that is the one named, with
// another catalog's objects and no error. The statement is only read: what is
// sent keeps its bytes.
func checkShow(sql string, scope []string) error {
	c, err := sqesql.NewCursor(sql)
	if err != nil {
		// Whether it is a SHOW is unknown; one cannot be written without the word.
		if strings.Contains(strings.ToUpper(sql), "SHOW") {
			return errUnreadShow
		}
		return nil
	}
	if !c.Take("SHOW") {
		return nil
	}
	upper := strings.ReplaceAll(strings.ToUpper(sql), "\r", " ")
	if slices.ContainsFunc(cutClauses, func(clause string) bool { return strings.Contains(upper, clause) }) {
		return errUnreadShow
	}
	parts, object, ok := c.ShowName()
	if !ok {
		return errUnreadShow
	}
	// A shorter name starts with no catalog; it is left to the server.
	if object != 0 && len(parts) >= int(object) && !slices.Contains(scope, parts[0].Value) {
		return queryengine.NewError(queryengine.CodeNotFound, Kind, "", fmt.Sprintf("Catalog '%s' does not exist", parts[0].Value))
	}
	return nil
}

var errUnreadShow = queryengine.NewError(queryengine.CodeSyntax, Kind, "", "cannot tell which catalog this SHOW names; write it as SHOW ... IN catalog.schema")

// cutClauses start the clauses SQE cuts out of a text before it reads it, also
// out of a string (sqe-sql time_travel.rs).
var cutClauses = []string{
	" FOR VERSION AS OF ", " FOR TIMESTAMP AS OF ", " FOR SYSTEM_TIME AS OF ", " FOR INCREMENTAL BETWEEN SNAPSHOT ",
}
