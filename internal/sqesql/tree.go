package sqesql

import (
	"fmt"
	"slices"
	"strings"

	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/sqlglot-go/expressions"
	"github.com/maltzsama/sqlglot-go/tokens"
)

var dml = []expressions.Kind{expressions.KindInsert, expressions.KindUpdate, expressions.KindDelete, expressions.KindMerge}

// markerFor is a start of a name that text does not have.
func markerFor(text string) string {
	marker, text := "__sqesql", strings.ToLower(text)
	for strings.Contains(text, marker) {
		marker += "_"
	}
	return marker
}

// tree reads the tables of a query, of DML and of the body of CREATE. The
// parser says which names are tables but not where they are, so the text is
// parsed again with the last part of each candidate name replaced by a marker:
// the table nodes of the two trees come in the same order.
func (c *Cursor) tree(sql, form string) Analysis {
	a := Analysis{Form: form, Write: form != "QUERY"}
	root, err := dialect.ParseStatement(sqe, string(c.text))
	if err != nil || root.Kind() == expressions.KindCommand {
		return Analysis{Form: form, Write: true}
	}
	a.Write = a.Write || slices.Contains(dml, root.Kind()) || len(root.FindAll(expressions.KindInto)) > 0
	for _, kind := range dml {
		a.Write = a.Write || len(root.FindAll(kind)) > 0
	}
	tables := root.FindAll(expressions.KindTable)
	candidates := map[string]bool{}
	for _, t := range tables {
		for _, id := range identifiers(t) {
			candidates[strings.ToLower(id)] = true
		}
	}

	marker := markerFor(string(c.text))
	var chains [][]Part
	var marked strings.Builder
	copied := 0
	for i, t := range c.toks {
		chainEnd := i+1 == len(c.toks) || c.toks[i+1].TokenType != tokens.DOT ||
			i+2 < len(c.toks) && c.toks[i+2].TokenType == tokens.STAR
		if !chainEnd || t.TokenType == tokens.STRING || !candidates[strings.ToLower(t.Text)] {
			continue
		}
		first := i
		for first >= 2 && c.toks[first-1].TokenType == tokens.DOT {
			first -= 2
		}
		var parts []Part
		for j := first; j <= i; j += 2 {
			parts = append(parts, c.partAt(c.toks[j]))
		}
		fmt.Fprintf(&marked, `%s "%s%d" `, string(c.text[copied:t.Start]), marker, len(chains))
		copied = t.End + 1
		chains = append(chains, parts)
	}
	marked.WriteString(string(c.text[copied:]))
	again, err := dialect.ParseStatement(sqe, marked.String())
	var found []expressions.Expression
	if err == nil {
		found = again.FindAll(expressions.KindTable)
	}

	a.Complete = len(found) == len(tables)
	if !a.Complete {
		tables = nil
	}
	// The index in a.Names of the table each marker stands for.
	nameOf := map[int]int{}
	for i, t := range tables {
		if this := t.This(); this != nil && this.Kind() != expressions.KindIdentifier && this.Kind() != expressions.KindDot {
			// A table function. The table_* ones are read from the tokens below,
			// and another one SQE has not listed may read anything. The tables next
			// to it are still reported, for lineage.
			if !listedFunction(this) {
				a.Complete = false
			}
			continue
		}
		if !isTarget(t) && isCTE(t) {
			continue
		}
		chain := markerIn(found[i].This(), marker)
		// The dots around the marker must be those of the name: in FROM .t the
		// word before the dot is not a part of it.
		if chain < 0 || chain >= len(chains) || len(chains[chain]) != written(t) {
			a.Complete = false
			continue
		}
		n := named(Table, slices.Clone(chains[chain]), isTarget(t))
		n.Alias = t.Alias()
		nameOf[chain] = len(a.Names)
		a.Names = append(a.Names, n)
	}
	if a.Complete {
		wildcards(again, marker, chains, a.Names, nameOf)
	}
	return c.tableFunctions(a)
}

func listedFunction(call expressions.Expression) bool {
	switch call.Kind() {
	case expressions.KindGenerateSeries, expressions.KindExplodingGenerateSeries:
		return true
	case expressions.KindAnonymous:
		name := strings.ToLower(call.Name())
		return slices.ContainsFunc(sqe.TableFunctions(), func(f dialect.TableFunction) bool { return f.Name == name })
	}
	return false
}

// written is the number of parts of the name of a table node.
func written(table expressions.Expression) int {
	n := 0
	for _, arg := range []string{"this", "schema", "catalog"} {
		if part, ok := table.Arg(arg).(expressions.Expression); ok {
			n += len(part.FindAll(expressions.KindIdentifier))
		}
	}
	return n
}

// identifiers are the names inside the name of a table node, without its alias.
func identifiers(table expressions.Expression) []string {
	this := table.This()
	if this == nil {
		return nil
	}
	var out []string
	for _, id := range this.FindAll(expressions.KindIdentifier) {
		out = append(out, id.Name())
	}
	return out
}

// markerIn is the number of the marker inside node, or -1.
func markerIn(node expressions.Expression, marker string) int {
	n := -1
	if node == nil {
		return n
	}
	for _, id := range node.FindAll(expressions.KindIdentifier) {
		if number, ok := strings.CutPrefix(id.Name(), marker); ok {
			_, _ = fmt.Sscan(number, &n)
		}
	}
	return n
}

// wildcards gives each table the qualified wildcards of its own SELECT that
// spell it in full.
func wildcards(root expressions.Expression, marker string, chains [][]Part, names []Name, named map[int]int) {
	same := func(x, y Part) bool {
		fold := func(p Part) string {
			if p.Quoted {
				return p.Value
			}
			return lower(p.Value)
		}
		return fold(x) == fold(y)
	}
	for _, column := range root.FindAll(expressions.KindColumn) {
		if column.This() == nil || column.This().Kind() != expressions.KindStar {
			continue
		}
		wildcard := markerIn(column, marker)
		scope := column.Parent()
		for scope != nil && scope.Kind() != expressions.KindSelect {
			scope = scope.Parent()
		}
		if wildcard < 0 || scope == nil {
			continue
		}
		for _, table := range scope.FindAll(expressions.KindTable) {
			source := table.Parent()
			own := source != nil && source.Parent() == scope &&
				(source.Kind() == expressions.KindFrom || source.Kind() == expressions.KindJoin)
			chain := markerIn(table.This(), marker)
			i, ok := named[chain]
			if own && ok && table.Alias() == "" && slices.EqualFunc(chains[chain], chains[wildcard], same) {
				names[i].Wildcards = append(names[i].Wildcards, chains[wildcard][0].Start)
			}
		}
	}
}

// isCTE reports a short name that stands for a CTE visible where it is used.
func isCTE(table expressions.Expression) bool {
	if table.Arg("schema") != nil || table.Arg("catalog") != nil {
		return false
	}
	for child, parent := table, table.Parent(); parent != nil; child, parent = parent, parent.Parent() {
		with, ok := parent.Arg("with_").(expressions.Expression)
		if parent.Kind() == expressions.KindWith {
			with, ok = parent, true
		}
		if !ok || with == nil || parent.Kind() != expressions.KindWith && child == with {
			continue
		}
		for _, cte := range with.Expressions() {
			// Inside a CTE only those before it are visible, and itself when
			// the list is recursive.
			recursive, _ := with.Arg("recursive").(bool)
			if cte == child && !recursive {
				break
			}
			if alias, ok := cte.Arg("alias").(expressions.Expression); ok && folded(alias.This()) == folded(table.This()) {
				return true
			}
			if cte == child {
				break
			}
		}
	}
	return false
}

// folded is what SQE reads for an identifier of a query.
func folded(id expressions.Expression) string {
	if id == nil {
		return ""
	}
	if quoted, _ := id.Arg("quoted").(bool); quoted {
		return id.Name()
	}
	return lower(id.Name())
}

// isTarget reports the table a statement writes.
func isTarget(table expressions.Expression) bool {
	node := table
	parent := node.Parent()
	// INSERT INTO t (a, b) wraps the target in a Schema node.
	if parent != nil && parent.Kind() == expressions.KindSchema {
		node, parent = parent, parent.Parent()
	}
	// DELETE t, without FROM, holds its target apart.
	if parent != nil && parent.Kind() == expressions.KindDelete && parent.This() == nil {
		return true
	}
	return parent != nil && parent.This() == node &&
		(slices.Contains(dml, parent.Kind()) || parent.Kind() == expressions.KindInto)
}

// tableFunctions adds the tables the table_* functions read: (schema, table[,
// catalog]), all strings.
func (c *Cursor) tableFunctions(a Analysis) Analysis {
	for i := 0; i+1 < len(c.toks); i++ {
		metadata, ok := strings.CutPrefix(strings.ToLower(c.toks[i].Text), "table_")
		if !ok || !slices.Contains(metadataTables, metadata) || c.toks[i].TokenType == tokens.STRING || c.toks[i+1].TokenType != tokens.L_PAREN {
			continue
		}
		at := *c
		at.i = i + 1
		args, ok := at.arguments()
		var parts []Part
		for _, arg := range args {
			p, literal := c.literal(arg.value)
			ok = ok && literal && arg.name == ""
			parts = append(parts, p)
		}
		if !ok || len(parts) < 2 || len(parts) > 3 {
			a.Complete = false
			continue
		}
		if len(parts) == 3 {
			parts = []Part{parts[2], parts[0], parts[1]}
		}
		a.Names = append(a.Names, Name{Object: Table, Parts: parts, Argument: true, Metadata: metadata, Alias: at.alias()})
	}
	return a
}

// alias reads the alias that may follow a source of a query, or "".
func (c *Cursor) alias() string {
	if !c.Take("AS") && (c.End() || c.toks[c.i].TokenType != tokens.VAR && c.toks[c.i].TokenType != tokens.IDENTIFIER) {
		return ""
	}
	p, _ := c.part()
	return p.Value
}
