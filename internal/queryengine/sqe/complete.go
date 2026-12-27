package sqe

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/sqesql"
)

// unquotable is a name that reads the same with and without quotes.
var unquotable = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

var (
	// comments are the blanks and comments at the start of a text.
	comments = regexp.MustCompile(`^(?:\s+|--[^\n]*(?:\n|$)|/\*(?s:.*?)\*/)+`)
	// unquotedAlter is what follows the table in the ALTER TABLE statements that
	// SQE reads before its parser.
	unquotedAlter = regexp.MustCompile(`^(?:EXECUTE|CREATE|DROP\s+(?:BRANCH|TAG))\b`)
)

type insertion struct {
	at   int
	text string
}

// complete returns the text to send for sql: short names get the catalog and
// schema of the session in front of them, and every other byte stays. A catalog
// outside scope is refused, and so is a statement whose catalogs cannot all be
// told: SQE would take its own default, or for some statements write to another
// catalog than the one named (ADR 0032).
func (s *session) complete(sql string, scope []string) (string, error) {
	// SQE refuses GRANT and REVOKE in a scoped session with its own message.
	if c, err := sqesql.NewCursor(sql); err == nil && c.Take("GRANT", "REVOKE") {
		return sql, nil
	}
	a := sqesql.Analyze(sql)
	if !a.Complete || isCut(sql, a) {
		return "", refusedName(unread)
	}
	var inserts []insertion
	if a.Listed != 0 {
		in, err := s.completeListing(a, scope)
		if err != nil {
			return "", err
		}
		inserts = append(inserts, in)
	}
	// The catalog written before the procedure of a CALL, which comes first.
	before := ""
	for _, name := range a.Names {
		var added []insertion
		var err error
		switch {
		// A string of CALL; only table functions have a suffix. Under EXPLAIN it
		// is left: SQE explains no CALL.
		case name.Argument && name.Metadata == "":
			if a.Form == "CALL" {
				added, err = s.completeArgument(a, name, before, scope)
			}
		default:
			if a.Form == "CALL" {
				before = a.Value(name, 0)
			}
			added, err = s.completeName(sql, a, name, scope)
		}
		if err != nil {
			return "", err
		}
		inserts = append(inserts, added...)
	}
	slices.SortStableFunc(inserts, func(x, y insertion) int { return cmp.Compare(x.at, y.at) })
	var out strings.Builder
	copied := 0
	for _, in := range inserts {
		out.WriteString(sql[copied:in.at])
		out.WriteString(in.text)
		copied = in.at
	}
	out.WriteString(sql[copied:])
	// What is sent is read again: in a text no parser accepts, a prefix can
	// land beside the name it was meant for.
	if len(inserts) > 0 && !namesInFull(sqesql.Analyze(out.String())) {
		return "", refusedName(unread)
	}
	return out.String(), nil
}

const unread = "cannot tell which tables and catalogs this statement names, so it is not sent; " +
	"write it in a plainer form, with names as catalog.schema.table"

// namesInFull reports an analysis in which no name lacks its catalog. The new
// name of RENAME TO may.
func namesInFull(a sqesql.Analysis) bool {
	return a.Complete && a.Listed == 0 && !slices.ContainsFunc(a.Names, func(n sqesql.Name) bool {
		// The third argument of a table function is read apart from the others.
		return len(n.Parts) < int(n.Object) && !n.Rename && !(n.Argument && n.Metadata != "")
	})
}

// completeName is what one name of sql lacks, after checking its catalog.
func (s *session) completeName(sql string, a sqesql.Analysis, name sqesql.Name, scope []string) ([]insertion, error) {
	values := make([]string, len(name.Parts))
	for i := range name.Parts {
		values[i] = a.Value(name, i)
	}
	written := strings.Join(values, ".")
	missing := int(name.Object) - len(name.Parts)
	if a.Form == "SHOW CREATE SCHEMA" {
		if missing <= 0 && !slices.Contains(scope, values[0]) {
			return nil, unknownCatalog(values[0])
		}
		return nil, refusedName("SQE answers SHOW CREATE SCHEMA from its own default catalog, whatever catalog is written, so it is not sent")
	}
	switch {
	case missing < 0:
		return nil, refusedName(fmt.Sprintf("cannot tell the catalog of %q: write it as catalog.schema.table, "+
			`with a nested namespace as one quoted part ("a.b")`, written))
	case missing > 0 && name.Rename:
		// SQE keeps the new name in the catalog of the old one.
		return nil, nil
	case missing > 0 && s.catalog == "":
		return nil, refusedName(fmt.Sprintf("%q names no catalog and none is selected: write it in full, starting with the catalog", written))
	case missing > 1 && len(s.schema) == 0:
		return nil, refusedName(fmt.Sprintf("%q names no schema and none is selected: write it as schema.table or catalog.schema.table", written))
	}
	catalog := s.catalog
	if missing == 0 {
		catalog = values[0]
	}
	if !slices.Contains(scope, catalog) {
		return nil, unknownCatalog(catalog)
	}
	// SHOW SCHEMAS, TABLES and VIEWS cut their name at every dot.
	if a.Form == "SHOW" && name.Object != sqesql.Table && !plain(append(values, catalog)...) {
		return nil, refusedName(unlistable)
	}
	if missing == 0 {
		return nil, nil
	}
	if name.Argument {
		// table_x('schema', 'table') takes the catalog last.
		return []insertion{{at: name.Parts[len(name.Parts)-1].End + 1, text: ", '" + strings.ReplaceAll(catalog, "'", "''") + "'"}}, nil
	}
	bare := takesNoQuotes(sql, a, name)
	prefix, err := s.prefix(missing, bare)
	if err != nil {
		return nil, err
	}
	var inserts []insertion
	for _, at := range append([]int{name.Parts[0].Start}, name.Wildcards...) {
		text := prefix
		// ANALYZE"t" would glue an unquoted prefix to the word before it.
		if bare && at > 0 && !strings.ContainsRune(" \t\r\n(,", rune(sql[at-1])) {
			text = " " + prefix
		}
		inserts = append(inserts, insertion{at: at, text: text})
	}
	return inserts, nil
}

// takesNoQuotes reports a name that SQE 0.59.1 reads as text, quotes included:
// that of ANALYZE, of ALTER TABLE with EXECUTE, a branch or a tag, and before a
// time travel clause.
func takesNoQuotes(sql string, a sqesql.Analysis, name sqesql.Name) bool {
	rest := strings.ToUpper(comments.ReplaceAllString(sql[name.Parts[len(name.Parts)-1].End:], ""))
	return a.Form == "ANALYZE" ||
		a.Form == "ALTER TABLE" && unquotedAlter.MatchString(rest) ||
		slices.ContainsFunc([]string{"FOR VERSION AS OF ", "FOR TIMESTAMP AS OF ", "FOR SYSTEM_TIME AS OF "},
			func(clause string) bool { return strings.HasPrefix(rest, clause) })
}

// prefix is the "catalog." or "catalog.schema." of the session.
func (s *session) prefix(missing int, bare bool) (string, error) {
	// SQE names a nested namespace as one schema, "a.b".
	parts := []string{s.catalog, strings.Join(s.schema, ".")}[:missing]
	var out strings.Builder
	for _, part := range parts {
		text := part
		switch {
		case !bare:
			quoted, err := s.engine.dialect.QuoteIdent(part)
			if err != nil {
				return "", fmt.Errorf("quote the session's catalog and schema: %w", err)
			}
			text = quoted
		case !unquotable.MatchString(part):
			return "", refusedName(fmt.Sprintf("SQE takes no quoted name in this statement and %q needs quotes, so it cannot be filled in", part))
		}
		out.WriteString(text + ".")
	}
	return out.String(), nil
}

func refusedName(message string) error {
	return queryengine.NewError(queryengine.CodeSyntax, Kind, "", message)
}

func unknownCatalog(catalog string) error {
	return queryengine.NewError(queryengine.CodeNotFound, Kind, "", fmt.Sprintf("Catalog '%s' does not exist", catalog))
}
