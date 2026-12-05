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
	// noCatalog: the engine names a view as [schema.]view whatever the catalog the
	// session is on (SQL Server), so the database is not part of the name.
	noCatalog bool
}

// QualifyView is Dialect.QualifyView (#1214).
func (d *spec) QualifyView(catalog string, schema []string, name string) (string, error) {
	if d.view.noCatalog {
		catalog = ""
	}
	return d.Qualify(catalog, schema, name)
}

// CreateView is Dialect.CreateView (#1214). The query is checked before the
// engine's support is, so a script or a non-query is refused whatever the engine.
func (d *spec) CreateView(object, query string, replace bool) (string, error) {
	if strings.TrimSpace(object) == "" {
		return "", fmt.Errorf("%w: empty view name", ErrInvalid)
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
	if d.view.create == "" {
		return "", fmt.Errorf("%w: %s has no views", ErrUnsupported, d.name)
	}
	template := d.view.create
	if replace {
		template = d.view.replace
	}
	if template == "" {
		return "", fmt.Errorf("%w: %s cannot replace a view", ErrUnsupported, d.name)
	}
	return fmt.Sprintf(template, object, spans[0].Text), nil
}
