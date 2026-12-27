// Package sqesql reads a statement of the SQE dialect token by token: what it
// does and which objects it names, with the place of each name in the text.
package sqesql

import (
	"slices"
	"strings"
	"unicode"

	"github.com/maltzsama/baleia/internal/dialect"
	sqlglot "github.com/maltzsama/sqlglot-go"
	"github.com/maltzsama/sqlglot-go/dialects"
	"github.com/maltzsama/sqlglot-go/tokens"
)

var sqe = dialect.NewRegistry().MustGet(dialect.SQE)

// Part is one part of a name: its value without quotes and the bytes of the
// statement that spell it, quotes included.
type Part struct {
	Value      string
	Start, End int
	Quoted     bool
}

// Cursor walks the tokens of one statement.
type Cursor struct {
	text []rune
	toks []tokens.Token
	// at holds the byte offset of each rune of text, and the length of the text.
	at []int
	i  int
}

// NewCursor tokenizes sql. Offsets are those of sql.
func NewCursor(sql string) (*Cursor, error) {
	name, err := dialect.SqlglotDialect(sqe)
	if err != nil {
		return nil, err
	}
	// SQE ends a -- comment at a line feed only.
	c, err := newCursor(strings.ReplaceAll(sql, "\r", " "), name)
	if err != nil || !strings.Contains(sql, "\r") {
		return c, err
	}
	// Inside quotes a carriage return is part of the value.
	written, text := []rune(sql), slices.Clone(c.text)
	for _, t := range c.toks {
		if first := text[t.Start]; first == '"' || first == '\'' {
			copy(text[t.Start:t.End+1], written[t.Start:t.End+1])
		}
	}
	return newCursor(string(text), name)
}

func newCursor(text string, name dialects.DialectType) (*Cursor, error) {
	toks, err := sqlglot.Tokenize(text, name)
	if err != nil {
		return nil, err
	}
	c := &Cursor{text: []rune(text), toks: toks}
	c.openCommand(name)
	for i := range text {
		c.at = append(c.at, i)
	}
	c.at = append(c.at, len(text))
	return c, nil
}

// openCommand reads the words the tokenizer keeps as one string after a command
// such as CALL or EXPLAIN. A text it cannot read stays one string.
func (c *Cursor) openCommand(name dialects.DialectType) {
	if len(c.toks) < 2 || c.toks[0].TokenType != tokens.COMMAND || c.toks[1].TokenType != tokens.STRING {
		return
	}
	from := c.toks[0].End + 1
	rest, err := sqlglot.Tokenize(string(c.text[from:]), name)
	if err != nil {
		return
	}
	toks := c.toks[:1:1]
	for _, t := range rest {
		t.Start, t.End = t.Start+from, t.End+from
		toks = append(toks, t)
	}
	c.toks = toks
}

// End reports whether the statement is over.
func (c *Cursor) End() bool {
	return c.i >= len(c.toks) || c.toks[c.i].TokenType == tokens.SEMICOLON
}

// Word is the next token in upper case when it is an unquoted word, else "".
func (c *Cursor) Word() string {
	if c.End() {
		return ""
	}
	t := c.toks[c.i]
	if first := c.text[t.Start]; first != '_' && !unicode.IsLetter(first) || string(c.text[t.Start:t.End+1]) != t.Text {
		return ""
	}
	return strings.ToUpper(t.Text)
}

// Take consumes the next token when it is one of words.
func (c *Cursor) Take(words ...string) bool {
	if !slices.Contains(words, c.Word()) {
		return false
	}
	c.i++
	return true
}

func (c *Cursor) takeType(kind tokens.TokenType) bool {
	if c.End() || c.toks[c.i].TokenType != kind {
		return false
	}
	c.i++
	return true
}

// first is the first character of the next token, or 0 at the end.
func (c *Cursor) first() rune {
	if c.End() {
		return 0
	}
	return c.text[c.toks[c.i].Start]
}

func (c *Cursor) partAt(t tokens.Token) Part {
	return Part{Value: t.Text, Start: c.at[t.Start], End: c.at[t.End+1], Quoted: c.text[t.Start] == '"'}
}

// part reads one part of a name, with its case as written. A string is taken
// too: SHOW reads it as a name.
func (c *Cursor) part() (Part, bool) {
	if first := c.first(); c.End() || c.Word() == "" && first != '"' && first != '\'' {
		return Part{}, false
	}
	c.i++
	return c.partAt(c.toks[c.i-1]), true
}

// dotted reads a name. A string is not a name here.
func (c *Cursor) dotted() ([]Part, bool) {
	var parts []Part
	for {
		if c.first() == '\'' {
			return nil, false
		}
		p, ok := c.part()
		if !ok {
			return nil, false
		}
		parts = append(parts, p)
		if !c.takeType(tokens.DOT) {
			return parts, true
		}
	}
}
