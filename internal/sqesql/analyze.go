package sqesql

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/maltzsama/sqlglot-go/tokens"
)

// Name is one object a statement names.
type Name struct {
	Object Object
	// Parts are in catalog, schema, object order, as many as were written.
	Parts []Part
	Write bool
	// Argument marks a name given in strings to CALL or a table function. Its
	// parts may then come in another order in the text.
	Argument bool
	// Rename marks the new name of ALTER ... RENAME TO, which SQE puts in the
	// catalog of the old one when it names none.
	Rename bool
	// Wildcards are the offsets of the qualifiers of name.* that stand for this
	// table, which SQE matches only when they spell the table as FROM does.
	Wildcards []int
	// Metadata is the suffix of a metadata table ("snapshots" in t$snapshots),
	// which Parts leave out. The bytes of the last part still hold it.
	Metadata string
	Alias    string
}

// Analysis is what one statement does.
type Analysis struct {
	// Form is the kind of statement, such as "CALL" or "ALTER TABLE", and ""
	// for one that is not known.
	Form  string
	Write bool
	// Complete is false when the statement may name objects Names do not hold.
	Complete bool
	Names    []Name
}

var unknown = Analysis{Write: true}

// Value is what SQE reads for part i of n: it lower-cases the unquoted names of
// the sources of a query, and keeps the case of the names a statement writes,
// of string arguments and of the names in CALL, SHOW, ANALYZE and COMMENT ON.
func (a Analysis) Value(n Name, i int) string {
	p := n.Parts[i]
	verbatim := p.Quoted || n.Write || n.Argument ||
		a.Form == "CALL" || a.Form == "SHOW" || a.Form == "ANALYZE" || a.Form == "COMMENT"
	if verbatim {
		return p.Value
	}
	return lower(p.Value)
}

// lower folds ASCII letters only, as SQE does.
func lower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// Analyze reads one statement. A form it does not know is a write of unknown
// objects. Values keep the case of the text, which SQE folds in some
// statements and not in others.
func Analyze(sql string) Analysis {
	c, err := NewCursor(sql)
	// Offsets into bytes that are not UTF-8 would not be those of the runes.
	if err != nil || !utf8.ValidString(sql) || c.several() {
		return unknown
	}
	a := c.analyze(sql)
	slices.SortStableFunc(a.Names, func(x, y Name) int { return cmp.Compare(x.Parts[0].Start, y.Parts[0].Start) })
	return a
}

// several reports text after the end of the first statement.
func (c *Cursor) several() bool {
	i := slices.IndexFunc(c.toks, func(t tokens.Token) bool { return t.TokenType == tokens.SEMICOLON })
	return i >= 0 && slices.ContainsFunc(c.toks[i:], func(t tokens.Token) bool { return t.TokenType != tokens.SEMICOLON })
}

func (c *Cursor) analyze(sql string) Analysis {
	if c.first() == '(' {
		return c.tree(sql, "QUERY")
	}
	word := c.Word()
	switch {
	case c.Take("SELECT", "WITH", "VALUES"):
		return c.tree(sql, "QUERY")
	case c.Take("INSERT", "UPDATE", "DELETE", "MERGE"):
		return c.tree(sql, word)
	case c.Take("CREATE"):
		return c.create(sql)
	case c.Take("DROP"):
		return c.drop()
	case c.Take("ALTER"):
		return c.alter()
	case c.Take("TRUNCATE"):
		c.Take("TABLE")
		c.ifExists()
		return c.one("TRUNCATE", Table, true)
	case c.Take("ANALYZE"):
		c.Take("TABLE")
		return c.one("ANALYZE", Table, true)
	case c.Take("COMMENT"):
		return c.comment()
	case c.Take("EXPLAIN"):
		for c.Take("ANALYZE", "VERBOSE", "FULL") {
		}
		if c.Take("FORMAT") {
			c.i++
		}
		return c.inner(sql, "EXPLAIN")
	case c.Take("DESCRIBE", "DESC"):
		return c.describe(sql)
	case c.Take("SHOW"):
		return c.show()
	case c.Take("CALL"):
		return c.call()
	case c.Take("USE"):
		return Analysis{Form: word, Complete: true}
	case c.Take("SET", "RESET"):
		return Analysis{Form: "SET", Write: true, Complete: true}
	case c.Take("GRANT", "REVOKE", "ATTACH", "DETACH"):
		return Analysis{Form: word, Write: true}
	}
	return unknown
}

func (c *Cursor) ifExists() {
	if c.Take("IF") {
		c.Take("NOT")
		c.Take("EXISTS")
	}
}

// one is a statement about the object whose name comes next.
func (c *Cursor) one(form string, object Object, write bool) Analysis {
	a := Analysis{Form: form, Write: write}
	if parts, ok := c.dotted(); ok {
		a.Names, a.Complete = []Name{named(object, parts, write)}, true
	}
	return a
}

var metadataTables = []string{"snapshots", "manifests", "history", "files", "partitions", "refs"}

// IsMetadataTable reports a name such as t$snapshots, which reads the metadata
// of a table and not the table.
func IsMetadataTable(name string) bool {
	_, suffix := cutMetadata(name)
	return suffix != ""
}

func cutMetadata(name string) (table, suffix string) {
	if i := strings.LastIndexByte(name, '$'); i > 0 {
		if s := strings.ToLower(name[i+1:]); slices.Contains(metadataTables, s) {
			return name[:i], s
		}
	}
	return name, ""
}

func named(object Object, parts []Part, write bool) Name {
	n := Name{Object: object, Parts: parts, Write: write}
	last := &n.Parts[len(parts)-1]
	if object == Table {
		last.Value, n.Metadata = cutMetadata(last.Value)
	}
	return n
}

var objects = map[string]Object{"CATALOG": Catalog, "SCHEMA": Schema, "DATABASE": Schema, "TABLE": Table, "VIEW": Table}

// ddlObject consumes the kind of object a CREATE, DROP or ALTER is about.
func (c *Cursor) ddlObject() (string, Object) {
	word := c.Word()
	if word == "SECRET" {
		c.i++
		return word, 0
	}
	if object := objects[word]; object != 0 {
		c.i++
		if word == "DATABASE" {
			word = "SCHEMA"
		}
		return word, object
	}
	return "", 0
}

func (c *Cursor) create(sql string) Analysis {
	if c.Take("OR") {
		c.Take("REPLACE")
	}
	c.Take("TEMP", "TEMPORARY", "EXTERNAL")
	word, object := c.ddlObject()
	switch {
	case word == "SECRET":
		return Analysis{Form: "CREATE SECRET", Write: true}
	case object == 0:
		return unknown
	}
	c.ifExists()
	a := c.one("CREATE "+word, object, true)
	if object != Table || !a.Complete {
		return a
	}
	// The dialect cannot read every table clause, such as TBLPROPERTIES.
	alone := word == "TABLE" && c.onlyDefines()
	// What the new table or view is made from.
	body := c.tree(sql, a.Form)
	if !body.Complete && alone {
		return a
	}
	for _, n := range body.Names {
		if n.Parts[len(n.Parts)-1].Start != a.Names[0].Parts[len(a.Names[0].Parts)-1].Start {
			a.Names = append(a.Names, n)
		}
	}
	a.Complete = body.Complete
	return a
}

// onlyDefines reports a column list and clauses in which nothing can bring in
// another table, or another statement.
func (c *Cursor) onlyDefines() bool {
	if c.i >= len(c.toks) || c.toks[c.i].TokenType != tokens.L_PAREN {
		return false
	}
	return !slices.ContainsFunc(c.toks[c.i:], func(t tokens.Token) bool {
		return t.TokenType == tokens.SEMICOLON || t.TokenType != tokens.STRING &&
			slices.Contains([]string{"AS", "SELECT", "FROM", "LIKE", "CLONE", "REFERENCES", "INHERITS"}, strings.ToUpper(t.Text))
	})
}

func (c *Cursor) drop() Analysis {
	word, object := c.ddlObject()
	switch {
	case word == "SECRET":
		return Analysis{Form: "DROP SECRET", Write: true}
	case object == 0:
		return unknown
	}
	c.ifExists()
	a := c.one("DROP "+word, object, true)
	for a.Complete && c.takeType(tokens.COMMA) {
		next := c.one(a.Form, object, true)
		a.Names, a.Complete = append(a.Names, next.Names...), next.Complete
	}
	return a
}

func (c *Cursor) alter() Analysis {
	word, object := c.ddlObject()
	if object == 0 || word == "VIEW" {
		return unknown
	}
	c.ifExists()
	a := c.one("ALTER "+word, object, true)
	if a.Complete && c.Take("RENAME") && c.Take("TO") {
		to := c.one(a.Form, object, true)
		for i := range to.Names {
			to.Names[i].Rename = true
		}
		a.Names, a.Complete = append(a.Names, to.Names...), to.Complete
	}
	return a
}

func (c *Cursor) comment() Analysis {
	c.ifExists()
	if !c.Take("ON") {
		return unknown
	}
	switch {
	case c.Take("TABLE"):
		return c.one("COMMENT", Table, true)
	case c.Take("COLUMN"):
		a := Analysis{Form: "COMMENT", Write: true}
		if parts, ok := c.dotted(); ok && len(parts) > 1 {
			a.Names, a.Complete = []Name{named(Table, parts[:len(parts)-1], true)}, true
		}
		return a
	}
	// SQE comments only tables and columns.
	return Analysis{Form: "COMMENT", Write: true}
}

// inner is a statement that explains the one after it. EXPLAIN ANALYZE runs
// it; SQE 0.59 accepts only a query there, so a write is reported as one.
func (c *Cursor) inner(sql, form string) Analysis {
	// A chain of them is refused by SQE, and reading each would take long.
	if c.End() || c.Word() == "EXPLAIN" || c.Word() == "DESCRIBE" || c.Word() == "DESC" {
		return unknown
	}
	offset := c.at[c.toks[c.i].Start]
	a := Analyze(sql[offset:])
	for _, n := range a.Names {
		for i := range n.Parts {
			n.Parts[i].Start += offset
			n.Parts[i].End += offset
		}
		for i := range n.Wildcards {
			n.Wildcards[i] += offset
		}
	}
	a.Form = form
	return a
}

func (c *Cursor) describe(sql string) Analysis {
	switch {
	case c.Take("OUTPUT", "INPUT"):
		// The name of a prepared statement.
		return Analysis{Form: "DESCRIBE", Complete: true}
	case c.Word() == "SELECT" || c.Word() == "WITH":
		return c.inner(sql, "DESCRIBE")
	}
	c.Take("TABLE")
	return c.one("DESCRIBE", Table, false)
}

func (c *Cursor) show() Analysis {
	a := Analysis{Form: "SHOW", Complete: true}
	c.SkipShowModifiers()
	switch {
	case c.End() || c.Take("CATALOGS", "DATABASES", "FUNCTIONS", "SECRETS", "SESSION", "VARIABLES", "STATUS", "COLLATION", "MASKING", "LIKE"):
		return a
	case c.Take("GRANTS"):
		// ON takes a namespace or a table, which the text does not tell apart.
		a.Complete = !c.Take("ON")
		return a
	case c.Word() == "EFFECTIVE" && c.i+1 < len(c.toks) && strings.EqualFold(c.toks[c.i+1].Text, "GRANTS"):
		return a
	case c.Take("COLUMNS", "FIELDS"):
		if !c.Take("FROM", "IN") {
			a.Complete = false
			return a
		}
		a = c.one("SHOW", Table, false)
		// FROM t FROM s is s.t, which is not read here.
		a.Complete = a.Complete && !c.Take("FROM", "IN")
		return a
	case c.Take("PARTITIONS"):
		return c.one("SHOW", Table, false)
	}
	switch c.Word() {
	case "SCHEMAS", "TABLES", "VIEWS", "MATERIALIZED", "CREATE", "STATS", "TAGS", "EFFECTIVE":
	default:
		return unknown
	}
	parts, object, ok := c.ShowName()
	switch {
	case !ok || slices.ContainsFunc(parts, func(p Part) bool { return c.quotedByString(p) }):
		a.Complete = false
	case object != 0:
		a.Names = []Name{named(object, parts, false)}
	}
	return a
}

func (c *Cursor) quotedByString(p Part) bool {
	i, _ := slices.BinarySearch(c.at, p.Start)
	return c.text[i] == '\''
}
