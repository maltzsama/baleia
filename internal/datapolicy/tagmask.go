package datapolicy

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Column is one column of a catalog table as a mask by tag needs it (ADR
// 0033): its tags (sorted lowercase; nil when it has none or its value cannot
// be read) and its type.
type Column struct {
	Tags       []string
	TypeSystem string
	NativeType string
}

// CatalogColumns is schema → table → column name → Column, keyed as Trino
// resolves them (lowercase).
type CatalogColumns map[string]map[string]map[string]Column

// TagMask is a published mask by tag (ADR 0033): every column of the catalog
// that carries Tag, or that has no tags when Tag is empty, is masked with the
// template. Priority is unique among the catalog's masks by tag and decides
// between two matching tags on one column; a mask on the column itself wins.
type TagMask struct {
	Name           string       `json:"name"`
	Tag            string       `json:"tag,omitempty"`
	Priority       int32        `json:"priority"`
	To             []Subject    `json:"to"`
	Template       MaskTemplate `json:"template"`
	ConstantValue  string       `json:"constant_value,omitempty"`
	KeepCharacters int32        `json:"keep_characters,omitempty"`
	KeepFrom       string       `json:"keep_from,omitempty"`
}

// Matches reports whether a column with these tags is covered by the tag mask.
func (m TagMask) Matches(tags []string) bool {
	if m.Tag == "" {
		return len(tags) == 0
	}
	return slices.Contains(tags, m.Tag)
}

// Mask is the column mask the tag mask produces for the named column. A
// template that does not fit the column's type gives NULL (ADR 0033): the
// constant, partial and sha256 templates are for character columns. The
// expression is compiled in the restricted language, so Trino receives only
// what the language allows.
func (m TagMask) Mask(column string, col Column) ColumnMask {
	return ColumnMask{
		Name:       m.Name,
		Priority:   m.Priority,
		To:         m.To,
		Expression: tagMaskExpression(m.Template, m.ConstantValue, m.KeepCharacters, m.KeepFrom, column, col),
	}
}

// nullMask is the expression of a column masked with NULL, and what a template
// that does not fit the column's type gives.
const nullMask = "NULL"

// isCharacter reports whether the column's type is an unbounded character type
// the constant, partial and sha256 templates fit. Only known character types
// count: matching by substring would treat a struct with a field named
// "charge" as character, and a bounded type (varchar(n), char(n)) could make the
// mask expression wider than the column and fail the query at Trino. Arrays
// and bounded types fall back to NULL.
func isCharacter(typeSystem, nativeType string) bool {
	t := strings.ToLower(strings.TrimSpace(nativeType))
	if strings.Contains(t, "[]") || strings.Contains(t, "(") {
		return false
	}
	switch typeSystem {
	case "iceberg":
		return t == "string"
	case "trino":
		return t == "varchar"
	case "postgresql", "postgres":
		switch t {
		case "varchar", "text", "character varying":
			return true
		}
	}
	return false
}

func tagMaskExpression(template MaskTemplate, constant string, keep int32, keepFrom, column string, col Column) string {
	if template == MaskTemplateNull || template == "" {
		return nullMask
	}
	if !isCharacter(col.TypeSystem, col.NativeType) {
		return nullMask
	}
	var expr string
	switch template {
	case MaskTemplateConstant:
		expr = "'" + strings.ReplaceAll(constant, "'", "''") + "'"
	case MaskTemplatePartial:
		quoted := quoteIdentifier(column)
		n := strconv.FormatInt(int64(keep), 10)
		if keepFrom == "start" {
			expr = fmt.Sprintf("CASE WHEN %s IS NULL THEN NULL WHEN length(%s) > %s THEN concat(substr(%s, 1, %s), '***') ELSE '***' END", quoted, quoted, n, quoted, n)
		} else {
			expr = fmt.Sprintf("CASE WHEN %s IS NULL THEN NULL WHEN length(%s) > %s THEN concat('***', substr(%s, -%s)) ELSE '***' END", quoted, quoted, n, quoted, n)
		}
	case MaskTemplateSHA256:
		expr = fmt.Sprintf("to_hex(sha256(to_utf8(%s)))", quoteIdentifier(column))
	default:
		return nullMask
	}
	compiled, err := Compile(expr, []string{column})
	if err != nil {
		return nullMask
	}
	return compiled
}

// catalogTagMasks returns the enabled, valid masks by tag of a catalog's
// policies, ordered by name.
func catalogTagMasks(policies []Policy) []TagMask {
	var out []TagMask
	for _, p := range policies {
		if p.State != StateEnabled || p.Validation != ValidationValid || p.Kind != KindTagMask {
			continue
		}
		out = append(out, TagMask{
			Name: p.Name, Tag: p.Target.Tag, Priority: p.Priority, To: p.Subjects,
			Template: p.Template, ConstantValue: p.ConstantValue, KeepCharacters: p.KeepCharacters, KeepFrom: p.KeepFrom,
		})
	}
	slices.SortFunc(out, func(a, b TagMask) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// addTagMasks expands masks by tag into tables for the catalog's columns. A
// column keeps its own masks and gains the matching masks by tag: a mask on
// the column itself wins over a mask by tag for the subjects it applies to
// (its priority is demoted below the column's own masks), while the masks by
// tag still cover the other subjects. Two tags on one column both stay,
// decided by their catalog-wide priority.
func addTagMasks(tables map[string]map[string]*TablePolicies, tagMasks []TagMask, columns CatalogColumns) {
	if len(tagMasks) == 0 || len(columns) == 0 {
		return
	}
	for schema, schemaCols := range columns {
		for table, tableCols := range schemaCols {
			for column, col := range tableCols {
				var matching []TagMask
				for _, tm := range tagMasks {
					if tm.Matches(col.Tags) {
						matching = append(matching, tm)
					}
				}
				if len(matching) == 0 {
					continue
				}
				t := tables[schema][table]
				var existing []ColumnMask
				if t != nil {
					existing = t.ColumnMasks[column]
				}
				priorities := tagMaskPriorities(matching, existing)
				added := make([]ColumnMask, 0, len(matching))
				for i, tm := range matching {
					m := tm.Mask(column, col)
					m.Priority = priorities[i]
					added = append(added, m)
				}
				if tables[schema] == nil {
					tables[schema] = map[string]*TablePolicies{}
				}
				if t == nil {
					t = &TablePolicies{}
					tables[schema][table] = t
				}
				if t.ColumnMasks == nil {
					t.ColumnMasks = map[string][]ColumnMask{}
				}
				t.ColumnMasks[column] = append(existing, added...)
				slices.SortFunc(t.ColumnMasks[column], func(a, b ColumnMask) int { return strings.Compare(a.Name, b.Name) })
			}
		}
	}
}

// tagMaskPriorities gives the effective priorities of the matching masks by tag
// on one column: their authored priorities, or values below the lowest mask on
// the column itself when it has one, keeping their relative order. A mask on
// the column then wins for the subjects it applies to, while the masks by tag
// still cover the others (ADR 0033). Authored priorities are non-negative and
// fit int32, so the demoted values fit int32 too.
func tagMaskPriorities(matching []TagMask, explicit []ColumnMask) []int32 {
	out := make([]int32, len(matching))
	for i, tm := range matching {
		out[i] = tm.Priority
	}
	if len(explicit) == 0 {
		return out
	}
	floor := int64(explicit[0].Priority)
	for _, m := range explicit[1:] {
		if int64(m.Priority) < floor {
			floor = int64(m.Priority)
		}
	}
	maxTag := int64(matching[0].Priority)
	for _, tm := range matching[1:] {
		if int64(tm.Priority) > maxTag {
			maxTag = int64(tm.Priority)
		}
	}
	const minInt32 = int64(-1 << 31)
	for i, tm := range matching {
		effective := floor - 1 - (maxTag - int64(tm.Priority))
		if effective < minInt32 {
			effective = minInt32
		}
		out[i] = int32(effective)
	}
	return out
}

// ExpandTagMasks returns a copy of catalog with its masks by tag expanded into
// its tables again for columns: whatever a mask by tag produced before is
// replaced (masks named after a tag mask), and a column with an explicit mask
// keeps it, winning over the masks by tag (ADR 0033). Columns no longer
// present, or no longer matching, lose their mask by tag.
func ExpandTagMasks(c CatalogContent, columns CatalogColumns) CatalogContent {
	out := c
	if len(c.TagMasks) == 0 {
		return out
	}
	names := make(map[string]bool, len(c.TagMasks))
	for _, tm := range c.TagMasks {
		names[tm.Name] = true
	}
	out.Tables = tablesWithoutMasks(c.Tables, names)
	addTagMasks(out.Tables, out.TagMasks, columns)
	return out
}

// tablesWithoutMasks returns a copy of tables leaving out every column mask
// named in names, and the tables and schemas left empty.
func tablesWithoutMasks(tables map[string]map[string]*TablePolicies, names map[string]bool) map[string]map[string]*TablePolicies {
	out := make(map[string]map[string]*TablePolicies, len(tables))
	for schema, schemaTables := range tables {
		for table, t := range schemaTables {
			if t == nil {
				continue
			}
			kept := &TablePolicies{RowPolicies: slices.Clone(t.RowPolicies)}
			for column, masks := range t.ColumnMasks {
				for _, m := range masks {
					if names[m.Name] {
						continue
					}
					if kept.ColumnMasks == nil {
						kept.ColumnMasks = map[string][]ColumnMask{}
					}
					kept.ColumnMasks[column] = append(kept.ColumnMasks[column], m)
				}
			}
			if len(kept.RowPolicies) == 0 && len(kept.ColumnMasks) == 0 {
				continue
			}
			if out[schema] == nil {
				out[schema] = map[string]*TablePolicies{}
			}
			out[schema][table] = kept
		}
	}
	return out
}
