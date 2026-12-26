package sqesql

import (
	"strings"

	"github.com/maltzsama/sqlglot-go/tokens"
)

// procedure is one CALL system.<name> of SQE 0.59 (sqe-sql procedures.rs; the
// read-only ones are those of ProcedureTier::ReadOnly in maintenance.rs).
type procedure struct {
	read bool
	// dryRun says what dry_run defaults to, for a procedure that only reads
	// when it is true.
	dryRun *bool
	// optional is true for one that may name nothing.
	optional bool
}

var (
	no, yes    = false, true
	procedures = map[string]procedure{
		"rewrite_data_files":           {},
		"expire_snapshots":             {},
		"rewrite_manifests":            {},
		"register_table":               {},
		"drop_table":                   {},
		"set_current_snapshot":         {},
		"rollback_to_snapshot":         {},
		"reproject_column_tags":        {},
		"remove_orphan_files":          {dryRun: &no},
		"purge_orphan_locations":       {dryRun: &yes},
		"table_health":                 {read: true},
		"suggest_bloom_filter_columns": {read: true},
		"refresh_catalog_cache":        {read: true, optional: true},
	}
	argumentObjects = map[string]Object{"table": Table, "schema": Schema, "namespace": Schema, "catalog": Catalog}
)

// argument is one argument of a call: its name, "" when positional, and its
// value when that is a single token.
type argument struct {
	name  string
	value *tokens.Token
}

// arguments reads the parenthesised list that ends the statement.
func (c *Cursor) arguments() ([]argument, bool) {
	if !c.takeType(tokens.L_PAREN) {
		return nil, false
	}
	var args []argument
	for !c.takeType(tokens.R_PAREN) {
		var a argument
		if c.i+1 < len(c.toks) && c.toks[c.i+1].Text == "=>" {
			a.name = strings.ToLower(c.toks[c.i].Text)
			c.i += 2
		}
		start, depth := c.i, 0
		for !c.End() {
			switch kind := c.toks[c.i].TokenType; {
			case kind == tokens.L_PAREN:
				depth++
			case kind == tokens.R_PAREN && depth > 0:
				depth--
			}
			if depth == 0 && c.i > start && (c.toks[c.i].TokenType == tokens.COMMA || c.toks[c.i].TokenType == tokens.R_PAREN) {
				break
			}
			c.i++
		}
		if c.End() {
			return nil, false
		}
		if c.i == start+1 {
			a.value = &c.toks[start]
		}
		args = append(args, a)
		c.takeType(tokens.COMMA)
	}
	return args, true
}

// literal is the inside of a single-quoted string written without escapes, so
// that its bytes are those of its value.
func (c *Cursor) literal(t *tokens.Token) (Part, bool) {
	if t == nil || string(c.text[t.Start:t.End+1]) != "'"+t.Text+"'" {
		return Part{}, false
	}
	return Part{Value: t.Text, Start: c.at[t.Start+1], End: c.at[t.End]}, true
}

// split cuts the dotted name SQE reads in a CALL argument. It does not take
// quotes off the parts.
func split(p Part) ([]Part, bool) {
	var parts []Part
	at := p.Start
	for _, s := range strings.Split(p.Value, ".") {
		v := strings.TrimSpace(s)
		if v == "" {
			return nil, false
		}
		start := at + strings.Index(s, v)
		parts = append(parts, Part{Value: v, Start: start, End: start + len(v)})
		at += len(s) + 1
	}
	return parts, true
}

func (c *Cursor) call() Analysis {
	// Only a procedure SQE has takes the form CALL; it refuses every other.
	a := Analysis{Write: true}
	name, ok := c.dotted()
	if !ok || len(name) < 2 || len(name) > 3 || !strings.EqualFold(name[len(name)-2].Value, "system") {
		return a
	}
	proc := strings.ToLower(name[len(name)-1].Value)
	p, known := procedures[proc]
	if !known {
		return a
	}
	a.Form = "CALL"
	if p.optional && c.End() {
		a.Write, a.Complete = false, true
		return a
	}
	args, ok := c.arguments()
	if !ok || !c.End() {
		return a
	}
	a.Write = !p.read
	a.Complete = true
	if p.dryRun != nil {
		dryRun := *p.dryRun
		for _, arg := range args {
			if arg.name == "dry_run" {
				dryRun = arg.value != nil && strings.EqualFold(arg.value.Text, "true")
			}
		}
		a.Write = !dryRun
	}
	// SQE documents sqe.system.reproject_column_tags: that sqe is no catalog.
	if len(name) == 3 && (proc != "reproject_column_tags" || !strings.EqualFold(name[0].Value, "sqe")) {
		a.Names = append(a.Names, Name{Object: Catalog, Parts: name[:1], Write: a.Write})
	}
	found := false
	add := func(object Object, parts []Part, ok bool) {
		if !ok {
			a.Complete = false
			return
		}
		// Not named: in a string of CALL, t$files is no metadata table.
		a.Names = append(a.Names, Name{Object: object, Parts: parts, Write: a.Write, Argument: true})
		found = true
	}
	for i, arg := range args {
		object := argumentObjects[arg.name]
		switch {
		case object != 0:
			value, ok := c.literal(arg.value)
			parts, cut := split(value)
			add(object, parts, ok && cut)
		case arg.name != "":
		case proc == "rollback_to_snapshot" && len(args) == 3:
			// (schema, table, snapshot id)
			if i == 0 {
				// SQE joins the two with a dot and cuts that.
				schema, ok1 := c.literal(arg.value)
				table, ok2 := c.literal(args[1].value)
				first, cut1 := split(schema)
				last, cut2 := split(table)
				add(Table, append(first, last...), ok1 && ok2 && cut1 && cut2)
			}
		default:
			a.Complete = false
		}
	}
	a.Complete = a.Complete && (found || p.optional)
	return a
}
