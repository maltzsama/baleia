package sqesql

import (
	"regexp"
	"strings"

	"github.com/maltzsama/sqlglot-go/tokens"
)

// Switch is where USE or SET CATALOG moves a session. An empty field stays.
type Switch struct{ Catalog, Schema string }

var unquotedName = regexp.MustCompile(`^[\p{L}_][\p{L}0-9_$]*$`)

// useCatalog consumes the CATALOG of USE CATALOG name. Before the end or a dot
// it is the name of a schema.
func (c *Cursor) useCatalog() bool {
	if c.Word() != "CATALOG" || c.i+1 >= len(c.toks) {
		return false
	}
	if next := c.toks[c.i+1].TokenType; next == tokens.SEMICOLON || next == tokens.DOT {
		return false
	}
	c.i++
	return true
}

// use reads the name after USE or SET CATALOG as SQE 0.59.1 does (sqe-sql
// classifier.rs and parse_use_target): the case as written, one part for a
// schema or a catalog, two for catalog.schema.
func (c *Cursor) use(sql, form string) Analysis {
	a := Analysis{Form: form}
	var names []string
	for {
		p, ok := c.part()
		if !ok || !readAsWritten(sql[p.Start:p.End], p) {
			return a
		}
		names = append(names, p.Value)
		if !c.takeType(tokens.DOT) {
			break
		}
	}
	switch {
	case !c.End():
		return a
	case form == "SET CATALOG" && len(names) == 1:
		a.Switch = &Switch{Catalog: names[0]}
	case form == "USE" && len(names) == 1:
		a.Switch = &Switch{Schema: names[0]}
	case form == "USE" && len(names) == 2:
		a.Switch = &Switch{Catalog: names[0], Schema: names[1]}
	}
	a.Complete = a.Switch != nil
	return a
}

// readAsWritten reports a part that SQE reads as the value taken here. SQE
// keeps backticks and single quotes in the name, and cuts a quoted name at its
// dots.
func readAsWritten(written string, p Part) bool {
	if !p.Quoted {
		return unquotedName.MatchString(written)
	}
	return p.Value != "" && !strings.Contains(p.Value, ".") &&
		written == `"`+strings.ReplaceAll(p.Value, `"`, `""`)+`"`
}
