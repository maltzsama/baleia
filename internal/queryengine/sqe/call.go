package sqe

import (
	"fmt"
	"slices"
	"strings"

	"github.com/maltzsama/baleia/internal/sqesql"
)

// completeArgument is what a name in a string of CALL lacks. SQE cuts it at
// every dot, keeps its quotes, and takes a name without a catalog to its own
// default catalog, whatever catalog stands before the procedure (sqe-sql
// procedures.rs). before is that catalog, or "".
func (s *session) completeArgument(a sqesql.Analysis, name sqesql.Name, before string, scope []string) ([]insertion, error) {
	values := make([]string, len(name.Parts))
	for i := range name.Parts {
		values[i] = a.Value(name, i)
	}
	written := strings.Join(values, ".")
	// A nested namespace makes a full name longer than its object.
	missing := max(int(name.Object)-len(values), 0)
	catalog := values[0]
	if missing > 0 {
		catalog = before
		if catalog == "" {
			catalog = s.catalog
		}
	}
	switch {
	case slices.ContainsFunc(values, func(v string) bool { return strings.ContainsAny(v, `"'`) }):
		return nil, refusedName(fmt.Sprintf("SQE keeps the quotes in a string of CALL: write %q without them", written))
	case name.Object == sqesql.Catalog && len(values) > 1:
		return nil, refusedName(fmt.Sprintf("%q is not the name of a catalog", written))
	case catalog == "":
		return nil, refusedName(fmt.Sprintf("%q names no catalog and none is selected: write it in full, starting with the catalog", written))
	case missing > 1 && (len(s.schema) == 0 || catalog != s.catalog):
		return nil, refusedName(fmt.Sprintf("%q names no schema and none is selected in %q: write it as schema.table", written, catalog))
	case before != "" && catalog != before:
		return nil, refusedName(fmt.Sprintf("CALL names the catalogs %q and %q, and SQE takes the one in %q: write one catalog", before, catalog, written))
	case !slices.Contains(scope, catalog):
		return nil, unknownCatalog(catalog)
	case missing == 0:
		return nil, nil
	}
	parts := []string{catalog}
	if missing > 1 {
		parts = append(parts, s.schema...)
	}
	// A string of CALL cannot hold a dot or a quote within one name.
	if !plain(parts...) {
		return nil, refusedName(fmt.Sprintf("a string of CALL cannot hold the names %q: write %q in full without them", parts, written))
	}
	return []insertion{{at: name.Parts[0].Start, text: strings.Join(parts, ".") + "."}}, nil
}
