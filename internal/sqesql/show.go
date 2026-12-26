package sqesql

import "github.com/maltzsama/sqlglot-go/tokens"

// Object is what a name stands for. Its value is the number of parts of a name
// that starts with a catalog.
type Object int

// The objects a statement names.
const (
	Catalog Object = iota + 1
	Schema
	Table
)

// SkipShowModifiers passes the words SQE allows between SHOW and what it shows.
func (c *Cursor) SkipShowModifiers() {
	for c.Take("TERSE", "EXTENDED", "FULL", "SESSION", "GLOBAL", "EXTERNAL") {
	}
}

// ShowName reads what follows SHOW, as SQE 0.59 does, and returns the name it
// gives. object is 0 when it gives none that is read here, and ok is false when
// the text cannot be read.
func (c *Cursor) ShowName() (parts []Part, object Object, ok bool) {
	c.SkipShowModifiers()
	switch {
	case c.End():
		return nil, 0, true
	case c.Word() == "":
		// SQE drops quotes and punctuation here and may still read a listing.
		return nil, 0, false
	case c.Take("SCHEMAS"):
		return c.listing(Catalog)
	case c.Take("TABLES", "VIEWS"):
		return c.listing(Schema)
	case c.Take("MATERIALIZED") && c.Take("VIEWS"):
		return c.listing(Schema)
	case c.Take("CREATE"):
		if c.Take("SCHEMA") {
			return c.object(Schema)
		}
		if c.Take("TABLE", "VIEW") {
			return c.object(Table)
		}
	case c.Take("STATS") && c.Take("FOR"), c.Take("TAGS") && c.Take("ON"):
		return c.object(Table)
	case c.Take("EFFECTIVE") && c.Take("POLICY"):
		for !c.End() && !c.Take("ON") {
			c.i++
		}
		return c.object(Table)
	}
	return nil, 0, true
}

// listing reads what follows SHOW SCHEMAS, TABLES or VIEWS.
func (c *Cursor) listing(object Object) ([]Part, Object, bool) {
	c.Take("HISTORY")
	if c.End() || c.Take("LIKE", "ILIKE", "WHERE", "LIMIT", "STARTS") {
		return nil, 0, true
	}
	if !c.Take("IN", "FROM") {
		return nil, 0, false
	}
	parts, ok := c.spaced()
	if !ok {
		return nil, 0, false
	}
	// FROM a FROM b is b.a.
	if c.Take("IN", "FROM") {
		outer, ok := c.part()
		if !ok {
			return nil, 0, false
		}
		parts = append([]Part{outer}, parts...)
	}
	return parts, object, true
}

// object reads the name of one object.
func (c *Cursor) object(object Object) ([]Part, Object, bool) {
	parts, ok := c.spaced()
	if !ok {
		return nil, 0, false
	}
	return parts, object, true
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
