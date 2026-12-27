package sqesql

import (
	"slices"

	"github.com/maltzsama/sqlglot-go/tokens"
)

// Object is what a name stands for. Its value is the number of parts of a name
// that starts with a catalog.
type Object int

// The objects a statement names.
const (
	Catalog Object = iota + 1
	Schema
	Table
)

// show reads what follows SHOW, as SQE 0.59 does (sqe-sql classifier.rs). A
// form it does not know is not Complete.
func (c *Cursor) show() Analysis {
	for c.Take("TERSE", "EXTENDED", "FULL", "SESSION", "GLOBAL", "EXTERNAL") {
	}
	a := Analysis{Form: "SHOW", Complete: true}
	switch {
	// These concern no catalog.
	case c.End() || c.Take("CATALOGS", "DATABASES", "FUNCTIONS", "SECRETS", "VARIABLES", "STATUS", "COLLATION", "MASKING", "ROLES", "CURRENT", "ROLE", "ALL", "LIKE"):
		return a
	case c.Take("GRANTS"):
		if c.Take("ON") {
			// catalog[.namespace[.table]]
			return c.shown(a, Catalog)
		}
		return a
	case c.Take("EFFECTIVE"):
		if c.Take("GRANTS") {
			return a
		}
		if c.Take("POLICY") {
			for !c.End() && !c.Take("ON") {
				c.i++
			}
			return c.shown(a, Table)
		}
	case c.Take("SCHEMAS"):
		return c.listing(a, Catalog)
	case c.Take("TABLES", "VIEWS"):
		return c.listing(a, Schema)
	case c.Take("MATERIALIZED") && c.Take("VIEWS"):
		return c.listing(a, Schema)
	case c.Take("CREATE"):
		if c.Take("SCHEMA") {
			a.Form = "SHOW CREATE SCHEMA"
			return c.shown(a, Schema)
		}
		if c.Take("TABLE", "VIEW") {
			return c.shown(a, Table)
		}
	case c.Take("STATS") && c.Take("FOR"), c.Take("TAGS") && c.Take("ON"), c.Take("PARTITIONS"):
		return c.shown(a, Table)
	case c.Take("COLUMNS", "FIELDS"):
		if !c.Take("FROM", "IN") {
			break
		}
		parts, ok := c.after()
		// FROM t FROM s is s.t, which is not read here.
		if !ok || c.Take("FROM", "IN") {
			break
		}
		a.Names = []Name{named(Table, parts, false)}
		return a
	}
	return unknown
}

// shown reads the name that ends a SHOW. Of a catalog, only the first part.
func (c *Cursor) shown(a Analysis, object Object) Analysis {
	parts, ok := c.spaced()
	if !ok || !c.End() || slices.ContainsFunc(parts, c.quotedByString) {
		a.Complete = false
		return a
	}
	if object == Catalog {
		parts = parts[:1]
	}
	a.Names = []Name{named(object, parts, false)}
	return a
}

// listing reads what follows SHOW SCHEMAS, TABLES or VIEWS.
func (c *Cursor) listing(a Analysis, object Object) Analysis {
	c.Take("HISTORY")
	at := c.at[c.toks[c.i-1].End+1]
	if c.End() || c.Take("LIKE", "ILIKE", "WHERE", "LIMIT", "STARTS") {
		a.Listed, a.At = object, at
		return a
	}
	a.Complete = false
	if !c.Take("IN", "FROM") {
		return a
	}
	parts, ok := c.after()
	if !ok {
		return a
	}
	// FROM a FROM b is b.a.
	if c.Take("IN", "FROM") {
		outer, ok := c.part()
		if !ok || c.quotedByString(outer) {
			return a
		}
		parts = append([]Part{outer}, parts...)
	}
	a.Names, a.Complete = []Name{named(object, parts, false)}, true
	return a
}

// after reads the name that follows IN or FROM. SQE takes some words there for
// the kind of what follows them, and a string is not a name.
func (c *Cursor) after() ([]Part, bool) {
	switch c.Word() {
	case "ACCOUNT", "DATABASE", "SCHEMA", "TABLE", "VIEW":
		return nil, false
	}
	parts, ok := c.spaced()
	return parts, ok && !slices.ContainsFunc(parts, c.quotedByString)
}

func (c *Cursor) quotedByString(p Part) bool {
	i, _ := slices.BinarySearch(c.at, p.Start)
	return c.text[i] == '\''
}

// spaced reads a dotted name. It fails on text glued to the name, which SQE may
// read as part of it.
func (c *Cursor) spaced() ([]Part, bool) {
	var parts []Part
	for {
		p, ok := c.part()
		if !ok {
			return nil, false
		}
		parts = append(parts, p)
		if c.End() {
			return parts, true
		}
		if c.toks[c.i].TokenType != tokens.DOT {
			return parts, c.toks[c.i].Start > c.toks[c.i-1].End+1
		}
		c.i++
	}
}
