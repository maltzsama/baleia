package sqe

import (
	"slices"
	"strings"

	"github.com/maltzsama/baleia/internal/sqesql"
)

// completeListing names the catalog, and the schema, of the session in a SHOW
// SCHEMAS, TABLES or VIEWS that names neither: SQE would list its own default
// catalog, and every schema of it.
func (s *session) completeListing(a sqesql.Analysis, scope []string) (insertion, error) {
	parts := []string{s.catalog}
	if a.Listed == sqesql.Schema {
		if len(s.schema) == 0 {
			return insertion{}, refusedName("SHOW TABLES and SHOW VIEWS list one schema and none is selected: write SHOW TABLES IN catalog.schema")
		}
		parts = append(parts, strings.Join(s.schema, "."))
	}
	switch {
	case s.catalog == "":
		return insertion{}, refusedName("this SHOW names no catalog and none is selected: write it with IN, starting with the catalog")
	case !slices.Contains(scope, s.catalog):
		return insertion{}, unknownCatalog(s.catalog)
	case !plain(parts...):
		return insertion{}, refusedName(unlistable)
	}
	prefix, err := s.prefix(len(parts), false)
	if err != nil {
		return insertion{}, err
	}
	return insertion{at: a.At, text: " IN " + strings.TrimSuffix(prefix, ".")}, nil
}

const unlistable = "SQE cuts the name of SHOW SCHEMAS, TABLES and VIEWS at every dot and reads no quote in it, " +
	"so a catalog or schema with a dot or a quote cannot be listed"

// plain reports names that hold no dot and no quote.
func plain(names ...string) bool {
	return !slices.ContainsFunc(names, func(n string) bool { return strings.ContainsAny(n, `."'`) })
}

// cutClauses start the clauses SQE cuts out of a text before it reads it, also
// out of a string (sqe-sql time_travel.rs).
var cutClauses = []string{
	" FOR VERSION AS OF ", " FOR TIMESTAMP AS OF ", " FOR SYSTEM_TIME AS OF ", " FOR INCREMENTAL BETWEEN SNAPSHOT ",
}

// isCut reports a CALL, SHOW or DESCRIBE that SQE would change before reading
// its names.
func isCut(sql string, a sqesql.Analysis) bool {
	if a.Form != "CALL" && a.Form != "DESCRIBE" && !strings.HasPrefix(a.Form, "SHOW") {
		return false
	}
	upper := strings.ReplaceAll(strings.ToUpper(sql), "\r", " ")
	return slices.ContainsFunc(cutClauses, func(clause string) bool { return strings.Contains(upper, clause) })
}
