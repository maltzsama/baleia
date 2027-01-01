package datapolicy

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/maltzsama/baleia/internal/db"
)

// Enforced reports whether an engine applies data policies. One that follows a
// connection never does, whatever its row says (ADR 0032).
func Enforced(e db.Engine) bool {
	return e.DataPolicies && !e.CatalogConnectionID.Valid
}

// WithheldFromForeignOPA reports whether an engine must have every catalog
// withheld while an external OPA governs (ADR 0033): a federated engine that
// does not ask an OPA. A direct engine's own database never went through OPA,
// so it is not withheld.
func WithheldFromForeignOPA(engineClass string, enforced bool) bool {
	return engineClass != "direct" && !enforced
}

// effectTable is what changes the rows of one table: no policy names, which
// change nothing an identity sees.
type effectTable struct {
	Schema string       `json:"schema"`
	Table  string       `json:"table"`
	Rows   RowEffect    `json:"rows"`
	Filter string       `json:"filter,omitempty"`
	Masks  []effectMask `json:"masks,omitempty"`
}

type effectMask struct {
	Column     string `json:"column"`
	Expression string `json:"expression"`
	Conflict   bool   `json:"conflict,omitempty"`
}

type effectCatalog struct {
	ID     string        `json:"id"`
	Names  []string      `json:"names"`
	Tables []effectTable `json:"tables"`
	// Rego is the catalog's hosted Rego (ADR 0034): a Rego catalog has no
	// tables, so it is named here so a Rego change changes the effect.
	Rego *CatalogRego `json:"rego,omitempty"`
	// Subject is the runner's identity, part of the effect only for a Rego
	// catalog, whose policy reads the bundle's subjects. A change to the
	// runner's teams or groups then changes the effect and invalidates its
	// stored rows, without hashing the whole subject map.
	Subject *Identity `json:"subject,omitempty"`
	// Tags is the catalog's data.tags under its engine names, part of the
	// effect only for a Rego catalog (ADR 0033): the Rego reads them, so a tag
	// change changes the effect and invalidates stored rows.
	Tags map[string]map[string]map[string]map[string][]string `json:"tags,omitempty"`
}

// Effect is a digest of what a revision's content does to the rows one Trino
// identity reads, in the catalogs named (nil is every catalog), and "" when it
// does nothing. A re-issued revision, or a change that concerns someone else,
// keeps it; a filter or mask that now reads differently for the identity
// changes it. An identity the subject map does not hold matches only
// "everyone" references, as the enforcing Rego does.
func Effect(c Content, identity string, catalogs []string) (string, error) {
	id := Identity(c.Subjects[identity])
	var out []effectCatalog
	for _, catalogID := range slices.Sorted(maps.Keys(c.Catalogs)) {
		if catalogs != nil && !slices.Contains(catalogs, catalogID) {
			continue
		}
		catalog := c.Catalogs[catalogID]
		var tables []effectTable
		for _, p := range PreviewCatalog(byExpression(catalog), id) {
			t := effectTable{Schema: p.Schema, Table: p.Table, Rows: p.Rows, Filter: p.Filter}
			for _, m := range p.Masks {
				t.Masks = append(t.Masks, effectMask{Column: m.Column, Expression: m.Expression, Conflict: m.Conflict})
			}
			tables = append(tables, t)
		}
		if len(tables) > 0 || catalog.Rego != nil {
			ec := effectCatalog{ID: catalogID, Names: slices.Sorted(slices.Values(catalog.Names)), Tables: tables}
			if catalog.Rego != nil {
				ec.Rego = catalog.Rego
				subject := id
				ec.Subject = &subject
				// The Rego reads data.tags under the catalog's names: a tag
				// change changes the effect and invalidates stored rows.
				for _, name := range catalog.Names {
					if tags, ok := c.Tags[name]; ok {
						if ec.Tags == nil {
							ec.Tags = map[string]map[string]map[string]map[string][]string{}
						}
						ec.Tags[name] = tags
					}
				}
			}
			out = append(out, ec)
		}
	}
	if len(out) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("datapolicy effect: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// byExpression is the catalog with each table's row policies ordered by what
// they say rather than by name, so a rename does not reorder the filter.
func byExpression(c CatalogContent) CatalogContent {
	out := CatalogContent{Names: c.Names, Tables: make(map[string]map[string]*TablePolicies, len(c.Tables))}
	for schema, tables := range c.Tables {
		out.Tables[schema] = make(map[string]*TablePolicies, len(tables))
		for name, t := range tables {
			if t == nil {
				continue
			}
			rows := slices.Clone(t.RowPolicies)
			slices.SortStableFunc(rows, func(a, b RowPolicy) int {
				return cmp.Or(strings.Compare(string(a.Mode), string(b.Mode)), strings.Compare(a.Using, b.Using))
			})
			out.Tables[schema][name] = &TablePolicies{RowPolicies: rows, ColumnMasks: t.ColumnMasks}
		}
	}
	return out
}
