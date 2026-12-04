// Package queryparams finds the named parameters of a query (":start_date")
// and replaces them with typed literals written for the target's dialect
// (#1216).
//
// Detection reads the SQL through the same tokenizer as statement splitting, so
// strings, comments, casts such as "::date" and every other use of ":" are not
// parameters. Binding never edits text by hand: each value is checked against
// its type and rendered by the dialect's own Literal, and the result is placed
// where the parameter was. A value therefore cannot change the structure of
// the statement. Identifiers cannot be parameters.
package queryparams

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maltzsama/baleia/internal/dialect"
	sqlglot "github.com/maltzsama/sqlglot-go"
	"github.com/maltzsama/sqlglot-go/tokens"
)

// Type is what a parameter's value is.
type Type string

// The parameter types.
const (
	Text      Type = "text"
	Number    Type = "number"
	Boolean   Type = "boolean"
	Date      Type = "date"
	Timestamp Type = "timestamp"
)

// Limits on what a person can send.
const (
	// MaxParameters bounds the distinct parameters of one run.
	MaxParameters = 50
	// MaxTextLength bounds a text value in runes.
	MaxTextLength = 10000
	// MaxNumberLength bounds a number's characters.
	MaxNumberLength = 40
)

// Problem codes, the same as the API's field codes.
const (
	CodeRequired      = "required"
	CodeInvalidFormat = "invalid_format"
	CodeTooLong       = "too_long"
)

// Param is one value to bind. A nil Value is NULL.
type Param struct {
	Name  string
	Type  Type
	Value *string
}

// Problem is one parameter that cannot be bound.
type Problem struct {
	Name string
	Code string
}

// Error lists the parameters that cannot be bound.
type Error struct{ Problems []Problem }

func (e *Error) Error() string {
	names := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		names[i] = p.Name + " (" + p.Code + ")"
	}
	return "query parameters: " + strings.Join(names, ", ")
}

// ErrTooMany means the SQL names more parameters than MaxParameters.
var ErrTooMany = errors.New("too many query parameters")

var nameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidName reports whether name can name a parameter.
func ValidName(name string) bool { return len(name) <= 63 && nameRe.MatchString(name) }

// occurrence is one ":name" in the SQL, as rune offsets [start, end).
type occurrence struct {
	name       string
	start, end int
}

// scan finds every parameter of sql. A colon makes a parameter when a name
// follows it with no space and no value sits right before it ("a:b" is a path,
// "x[1:2]" a slice, "::" a cast).
func scan(d dialect.Dialect, sql string) ([]occurrence, error) {
	name, err := dialect.SqlglotDialect(d)
	if err != nil {
		// A dialect the tokenizer does not know has no parameters to find.
		return nil, nil //nolint:nilerr // see above
	}
	lexemes, err := sqlglot.Tokenize(sql, name)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", dialect.ErrInvalid, err)
	}
	var out []occurrence
	for i, tok := range lexemes {
		if tok.TokenType != tokens.COLON || tok.Text != ":" || i+1 >= len(lexemes) {
			continue
		}
		next := lexemes[i+1]
		if next.Start != tok.End+1 || !nameRe.MatchString(next.Text) {
			continue
		}
		if i > 0 && adjacentValue(lexemes[i-1], tok) {
			continue
		}
		out = append(out, occurrence{name: next.Text, start: tok.Start, end: next.End + 1})
	}
	return out, nil
}

// adjacentValue reports whether prev ends right where the colon starts and is
// something a colon would continue: "a:b", "x[1:2]", "f(x):y".
func adjacentValue(prev, colon tokens.Token) bool {
	if prev.End+1 != colon.Start {
		return false
	}
	switch prev.TokenType {
	case tokens.COMMA, tokens.L_PAREN, tokens.L_BRACKET, tokens.L_BRACE, tokens.EQ, tokens.NEQ,
		tokens.LT, tokens.LTE, tokens.GT, tokens.GTE, tokens.PLUS, tokens.DASH, tokens.STAR, tokens.SLASH:
		return false
	}
	return true
}

// Names returns the distinct parameter names of sql in order of first use.
func Names(d dialect.Dialect, sql string) ([]string, error) {
	found, err := scan(d, sql)
	if err != nil {
		return nil, err
	}
	var names []string
	seen := map[string]bool{}
	for _, o := range found {
		if !seen[o.name] {
			seen[o.name] = true
			names = append(names, o.name)
		}
	}
	if len(names) > MaxParameters {
		return nil, ErrTooMany
	}
	return names, nil
}

// Bind replaces every parameter of sql with the literal of its value. SQL
// without parameters is returned as it came. A parameter with no value is a
// required problem; every problem is reported at once, and nothing is returned
// then. Values for names the SQL does not use are ignored.
func Bind(d dialect.Dialect, sql string, params []Param) (string, error) {
	found, err := scan(d, sql)
	if err != nil {
		return "", err
	}
	if len(found) == 0 {
		return sql, nil
	}
	byName := make(map[string]Param, len(params))
	for _, p := range params {
		byName[p.Name] = p
	}
	literals := map[string]string{}
	var problems []Problem
	for _, o := range found {
		if _, done := literals[o.name]; done {
			continue
		}
		p, ok := byName[o.name]
		if !ok {
			problems = append(problems, Problem{Name: o.name, Code: CodeRequired})
			literals[o.name] = ""
			continue
		}
		lit, code := literal(d, p)
		if code != "" {
			problems = append(problems, Problem{Name: o.name, Code: code})
		}
		literals[o.name] = lit
	}
	if len(literals) > MaxParameters {
		return "", ErrTooMany
	}
	if len(problems) > 0 {
		return "", &Error{Problems: problems}
	}

	runes := []rune(sql)
	var b strings.Builder
	at := 0
	for _, o := range found {
		b.WriteString(string(runes[at:o.start]))
		b.WriteString(literals[o.name])
		at = o.end
	}
	b.WriteString(string(runes[at:]))
	return b.String(), nil
}

var (
	numberRe = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)
	dateRe   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

// literal renders one value; the second result is a problem code or "".
func literal(d dialect.Dialect, p Param) (string, string) {
	switch p.Type {
	case Text, Number, Boolean, Date, Timestamp:
	default:
		// An unknown type is refused whatever the value, NULL included.
		return "", CodeInvalidFormat
	}
	if p.Value == nil {
		return "NULL", ""
	}
	v := *p.Value
	switch p.Type {
	case Text:
		if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			return "", CodeInvalidFormat
		}
		if utf8.RuneCountInString(v) > MaxTextLength {
			return "", CodeTooLong
		}
		out, err := d.Literal(v, dialect.TypeString)
		return out, codeOf(err)
	case Number:
		v = strings.TrimSpace(v)
		if v == "" {
			return "", CodeRequired
		}
		if len(v) > MaxNumberLength {
			return "", CodeTooLong
		}
		if !numberRe.MatchString(v) {
			return "", CodeInvalidFormat
		}
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return "", CodeInvalidFormat
		}
		// A negative number is wrapped so "a-:n" can never read as a comment.
		if strings.HasPrefix(v, "-") {
			return "(" + v + ")", ""
		}
		return v, ""
	case Boolean:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			out, err := d.Literal(true, dialect.TypeBoolean)
			return out, codeOf(err)
		case "false":
			out, err := d.Literal(false, dialect.TypeBoolean)
			return out, codeOf(err)
		}
		return "", CodeInvalidFormat
	case Date:
		v = strings.TrimSpace(v)
		if v == "" {
			return "", CodeRequired
		}
		if !dateRe.MatchString(v) {
			return "", CodeInvalidFormat
		}
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			return "", CodeInvalidFormat
		}
		out, err := d.Literal(v, dialect.TypeDate)
		return out, codeOf(err)
	case Timestamp:
		v = strings.TrimSpace(v)
		if v == "" {
			return "", CodeRequired
		}
		ts, ok := parseTimestamp(v)
		if !ok {
			return "", CodeInvalidFormat
		}
		out, err := d.Literal(ts, dialect.TypeTimestamp)
		return out, codeOf(err)
	}
	return "", CodeInvalidFormat
}

// parseTimestamp accepts a date and time with or without a zone; a zone is
// converted to UTC, as the dialects write timestamps without one.
func parseTimestamp(v string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", "2006-01-02T15:04", "2006-01-02 15:04"} {
		if ts, err := time.Parse(layout, v); err == nil {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
}

func codeOf(err error) string {
	if err != nil {
		return CodeInvalidFormat
	}
	return ""
}

// Definition is a parameter as a saved query keeps it: its name, type and an
// optional default. A value is never part of a definition.
type Definition struct {
	Name      string  `json:"name"`
	Type      Type    `json:"type"`
	Default   *string `json:"default,omitempty"`
	Sensitive bool    `json:"sensitive,omitempty"`
}

// DefinitionProblem is one fault of a definition; Field is "[i].name" for a
// name that is not one, otherwise "<name>" or "<name>.default".
type DefinitionProblem struct{ Field, Code string }

// Codes only definitions use.
const (
	CodeNotUnique  = "not_unique"
	CodeNotAllowed = "not_allowed"
)

// CheckDefinitions reports what is wrong with a set of definitions: too many,
// a name that is not one or is repeated, an unknown type, a default that is not
// a value of its type (the rules of a run), or a default on a sensitive
// parameter.
func CheckDefinitions(defs []Definition) []DefinitionProblem {
	if len(defs) > MaxParameters {
		return []DefinitionProblem{{Field: "", Code: CodeTooLong}}
	}
	d, ok := dialect.NewRegistry().Get(dialect.PostgreSQL)
	if !ok {
		return nil
	}
	var bad []DefinitionProblem
	seen := map[string]bool{}
	for i, def := range defs {
		switch {
		case !ValidName(def.Name):
			bad = append(bad, DefinitionProblem{Field: fmt.Sprintf("[%d].name", i), Code: CodeInvalidFormat})
			continue
		case seen[def.Name]:
			bad = append(bad, DefinitionProblem{Field: def.Name, Code: CodeNotUnique})
			continue
		}
		seen[def.Name] = true
		switch def.Type {
		case Text, Number, Boolean, Date, Timestamp:
		default:
			bad = append(bad, DefinitionProblem{Field: def.Name, Code: CodeInvalidFormat})
			continue
		}
		if def.Default == nil {
			continue
		}
		if def.Sensitive {
			bad = append(bad, DefinitionProblem{Field: def.Name + ".default", Code: CodeNotAllowed})
			continue
		}
		if _, code := literal(d, Param{Name: def.Name, Type: def.Type, Value: def.Default}); code != "" {
			bad = append(bad, DefinitionProblem{Field: def.Name + ".default", Code: code})
		}
	}
	return bad
}
