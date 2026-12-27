package sqesql

import (
	"slices"

	"github.com/maltzsama/sqlglot-go/tokens"
)

// Shared is state that SQE keeps per token, so that every tab of a user would
// share it (ADR 0032).
type Shared int

// The state a statement would set or end.
const (
	Transaction Shared = iota + 1
	WriteBranch
	SnapshotProperties
)

// transactionWords start the statements that open, mark or end a transaction,
// in every spelling of sqlparser, which SQE parses with, and ABORT.
var transactionWords = []string{"BEGIN", "COMMIT", "ROLLBACK", "END", "ABORT", "SAVEPOINT", "RELEASE"}

var explainWords = []string{"EXPLAIN", "DESCRIBE", "DESC", "ANALYZE", "VERBOSE", "FULL", "ESTIMATE", "QUERY", "PLAN"}

// shared looks at every statement of the text, so that none hides behind
// another.
func (c *Cursor) shared() Shared {
	at := *c
	for start := true; at.i < len(at.toks); at.i++ {
		if at.toks[at.i].TokenType == tokens.SEMICOLON {
			start = true
			continue
		}
		if start {
			if s := at.sharedFrom(); s != 0 {
				return s
			}
			start = false
		}
	}
	return 0
}

// sharedFrom reads the statement that starts at the cursor, which it leaves in
// place.
func (c Cursor) sharedFrom() Shared {
	// The tokenizer keeps what follows a word such as EXPLAIN as one string,
	// which NewCursor opens for the first statement only.
	if c.i > 0 && c.i+1 < len(c.toks) && c.toks[c.i].TokenType == tokens.COMMAND && c.toks[c.i+1].TokenType == tokens.STRING {
		one, err := NewCursor(string(c.text[c.toks[c.i].Start : c.toks[c.i+1].End+1]))
		if err != nil {
			return 0
		}
		c = *one
	}
	for c.takeType(tokens.L_PAREN) {
	}
	if c.Take("EXPLAIN") {
		c.skipExplainOptions()
	}
	switch {
	case slices.Contains(transactionWords, c.Word()):
		return Transaction
	case c.Take("START"):
		if c.Word() == "TRANSACTION" {
			return Transaction
		}
	case c.Take("SET", "RESET"):
		switch c.Word() {
		case "WRITE_BRANCH":
			return WriteBranch
		case "SNAPSHOT_PROPERTIES":
			return SnapshotProperties
		}
	}
	return 0
}

// skipExplainOptions moves to the statement that is explained.
func (c *Cursor) skipExplainOptions() {
	for {
		switch {
		case c.Take("FORMAT"):
			c.i++
		case c.Take(explainWords...):
		case c.takeType(tokens.L_PAREN):
			// (FORMAT JSON, ...) holds options; (BEGIN) holds the statement.
			if slices.Contains([]string{"ANALYZE", "VERBOSE", "FORMAT"}, c.Word()) {
				for !c.End() && !c.takeType(tokens.R_PAREN) {
					c.i++
				}
			}
		default:
			return
		}
	}
}
