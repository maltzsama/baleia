package dialect

import (
	"fmt"
	"strings"

	"github.com/maltzsama/sqlglot-go/expressions"
)

// viewSpec holds the statement templates of an engine: the object is %[1]s and
// the query %[2]s. An empty template means the engine cannot do it.
type viewSpec struct {
	create  string
	replace string
}

// CreateView is Dialect.CreateView (#1214).
func (d *spec) CreateView(object, query string, replace bool) (string, error) {
	if strings.TrimSpace(object) == "" {
		return "", fmt.Errorf("%w: empty view name", ErrInvalid)
	}
	template := d.view.create
	if replace {
		template = d.view.replace
	}
	if d.view.create == "" {
		return "", fmt.Errorf("%w: %s has no views", ErrUnsupported, d.name)
	}
	if template == "" {
		return "", fmt.Errorf("%w: %s cannot replace a view", ErrUnsupported, d.name)
	}
	spans, err := d.Statements(query)
	if err != nil {
		return "", err
	}
	if len(spans) != 1 {
		return "", fmt.Errorf("%w: a view takes exactly one query, got %d statements", ErrInvalid, len(spans))
	}
	expr, err := d.ParseStatement(spans[0].Text)
	if err != nil {
		return "", err
	}
	switch expr.Kind() {
	case expressions.KindSelect, expressions.KindUnion, expressions.KindExcept,
		expressions.KindIntersect, expressions.KindSubquery:
	default:
		return "", fmt.Errorf("%w: a view is defined by a SELECT query", ErrInvalid)
	}
	return fmt.Sprintf(template, object, spans[0].Text), nil
}
