package sqe

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	sqlglot "github.com/maltzsama/sqlglot-go"
	"github.com/maltzsama/sqlglot-go/tokens"
)

// checkShow refuses a SHOW that names a catalog outside scope. SQE answers
// some of them for its default catalog, when that is the one named, with
// another catalog's objects and no error. The statement is only read: what is
// sent keeps its bytes.
func checkShow(d queryengine.Dialect, sql string, scope []string) error {
	name, err := dialect.SqlglotDialect(d)
	if err != nil {
		return err
	}
	// SQE ends a -- comment at a line feed only.
	text := strings.ReplaceAll(sql, "\r", " ")
	toks, err := sqlglot.Tokenize(text, name)
	if err != nil {
		// Whether it is a SHOW is unknown; one cannot be written without the word.
		if strings.Contains(strings.ToUpper(sql), "SHOW") {
			return errUnreadShow
		}
		return nil
	}
	s := &statement{text: []rune(text), toks: toks}
	if !s.take("SHOW") {
		return nil
	}
	upper := strings.ToUpper(text)
	if slices.ContainsFunc(cutClauses, func(clause string) bool { return strings.Contains(upper, clause) }) {
		return errUnreadShow
	}
	catalog, err := s.showCatalog()
	if err != nil {
		return err
	}
	if catalog != nil && !slices.Contains(scope, *catalog) {
		return queryengine.NewError(queryengine.CodeNotFound, Kind, "", fmt.Sprintf("Catalog '%s' does not exist", *catalog))
	}
	return nil
}

var errUnreadShow = queryengine.NewError(queryengine.CodeSyntax, Kind, "", "cannot tell which catalog this SHOW names; write it as SHOW ... IN catalog.schema")

// cutClauses start the clauses SQE cuts out of a text before it reads it, also
// out of a string (sqe-sql time_travel.rs).
var cutClauses = []string{
	" FOR VERSION AS OF ", " FOR TIMESTAMP AS OF ", " FOR SYSTEM_TIME AS OF ", " FOR INCREMENTAL BETWEEN SNAPSHOT ",
}

// statement is a cursor over the tokens of one statement.
type statement struct {
	text []rune
	toks []tokens.Token
	i    int
}

func (s *statement) end() bool {
	return s.i >= len(s.toks) || s.toks[s.i].TokenType == tokens.SEMICOLON
}

// word is the next token in upper case when it is an unquoted word, else "".
func (s *statement) word() string {
	if s.end() {
		return ""
	}
	t := s.toks[s.i]
	if first := s.text[t.Start]; first != '_' && !unicode.IsLetter(first) || string(s.text[t.Start:t.End+1]) != t.Text {
		return ""
	}
	return strings.ToUpper(t.Text)
}

func (s *statement) take(words ...string) bool {
	if !slices.Contains(words, s.word()) {
		return false
	}
	s.i++
	return true
}

// part reads one part of a name, with its case as written.
func (s *statement) part() (string, bool) {
	if s.end() {
		return "", false
	}
	t := s.toks[s.i]
	if first := s.text[t.Start]; s.word() == "" && first != '"' && first != '\'' {
		return "", false
	}
	s.i++
	return t.Text, true
}

// name reads a dotted name. It fails on text glued to the name, which SQE may
// read as part of it.
func (s *statement) name() ([]string, bool) {
	var parts []string
	for {
		p, ok := s.part()
		if !ok {
			return nil, false
		}
		parts = append(parts, p)
		if s.end() {
			return parts, true
		}
		if s.toks[s.i].TokenType != tokens.DOT {
			return parts, s.toks[s.i].Start > s.toks[s.i-1].End+1
		}
		s.i++
	}
}

// showCatalog is the catalog the statement after SHOW names, nil when it names
// none, as SQE 0.59 reads it. A short name is left to the server.
func (s *statement) showCatalog() (*string, error) {
	for s.take("TERSE", "EXTENDED", "FULL", "SESSION", "GLOBAL", "EXTERNAL") {
	}
	switch {
	case s.end():
		return nil, nil
	case s.word() == "":
		// SQE drops quotes and punctuation here and may still read a listing.
		return nil, errUnreadShow
	case s.take("SCHEMAS"):
		return s.listing(1)
	case s.take("TABLES", "VIEWS"):
		return s.listing(2)
	case s.take("MATERIALIZED") && s.take("VIEWS"):
		return s.listing(2)
	case s.take("CREATE"):
		if s.take("SCHEMA") {
			return s.object(2)
		}
		if s.take("TABLE", "VIEW") {
			return s.object(3)
		}
	case s.take("STATS") && s.take("FOR"), s.take("TAGS") && s.take("ON"):
		return s.object(3)
	case s.take("EFFECTIVE") && s.take("POLICY"):
		for !s.end() && !s.take("ON") {
			s.i++
		}
		return s.object(3)
	}
	return nil, nil
}

// listing reads what follows SHOW SCHEMAS, TABLES or VIEWS. A name of at least
// qualified parts starts with a catalog.
func (s *statement) listing(qualified int) (*string, error) {
	s.take("HISTORY")
	if s.end() || s.take("LIKE", "ILIKE", "WHERE", "LIMIT", "STARTS") {
		return nil, nil
	}
	if !s.take("IN", "FROM") {
		return nil, errUnreadShow
	}
	parts, ok := s.name()
	if !ok {
		return nil, errUnreadShow
	}
	// FROM a FROM b is b.a.
	if s.take("IN", "FROM") {
		outer, ok := s.part()
		if !ok {
			return nil, errUnreadShow
		}
		parts = append([]string{outer}, parts...)
	}
	if len(parts) < qualified {
		return nil, nil
	}
	return &parts[0], nil
}

// object reads the name of one object.
func (s *statement) object(qualified int) (*string, error) {
	parts, ok := s.name()
	if !ok {
		return nil, errUnreadShow
	}
	if len(parts) < qualified {
		return nil, nil
	}
	return &parts[0], nil
}
