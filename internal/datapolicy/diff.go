package datapolicy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// Published is one policy as a revision holds it: the compiled expression that
// is enforced, not the text it was written as. A mask by tag is listed as its
// declaration (Tag and template) beside the column masks it expands into, so
// a change of the declaration is visible even when no column changes.
type Published struct {
	Kind     Kind
	Schema   string
	Table    string
	Column   string
	Name     string
	Mode     Mode
	Priority int32
	Subjects []Subject
	// Expression is the row filter's USING or the mask's expression.
	Expression string
	// Tag, Template, ConstantValue, KeepCharacters and KeepFrom are a mask by
	// tag's declaration.
	Tag            string
	Template       MaskTemplate
	ConstantValue  string
	KeepCharacters int32
	KeepFrom       string
}

// Change says what happened to a policy between two states.
type Change string

const (
	ChangeAdded   Change = "added"
	ChangeRemoved Change = "removed"
	ChangeChanged Change = "changed"
)

// Fields of a policy a change can name.
const (
	FieldMode       = "mode"
	FieldPriority   = "priority"
	FieldSubjects   = "subjects"
	FieldExpression = "expression"
	FieldTag        = "tag"
	FieldTemplate   = "template"
)

// PolicyChange is one policy that differs between two states. Before is nil
// for an added policy and After for a removed one; Fields names what a changed
// policy differs in.
type PolicyChange struct {
	Change Change
	Before *Published
	After  *Published
	Fields []string
}

// CatalogChange is what differs in one catalog. Names are its names on the
// engines that enforce policies; they are listed only when they differ.
type CatalogChange struct {
	CatalogID  uuid.UUID
	NamesFrom  []string
	NamesTo    []string
	Policies   []PolicyChange
	namesMoved bool
	regoMoved  bool
}

// PoliciesOf lists a catalog's policies in a fixed order: the masks by tag
// first (by name), then the tables by schema and table, rows before masks,
// then column, name and priority. The column masks a mask by tag expands into
// stay listed beside it, so a change of the columns changes the diff too.
func PoliciesOf(c CatalogContent) []Published {
	var out []Published
	tagMasks := slices.Clone(c.TagMasks)
	slices.SortFunc(tagMasks, func(a, b TagMask) int { return strings.Compare(a.Name, b.Name) })
	for _, tm := range tagMasks {
		out = append(out, Published{
			Kind: KindTagMask, Name: tm.Name, Tag: tm.Tag, Priority: tm.Priority,
			Subjects: tm.To, Template: tm.Template, ConstantValue: tm.ConstantValue,
			KeepCharacters: tm.KeepCharacters, KeepFrom: tm.KeepFrom,
		})
	}
	for _, schema := range slices.Sorted(maps.Keys(c.Tables)) {
		for _, table := range slices.Sorted(maps.Keys(c.Tables[schema])) {
			t := c.Tables[schema][table]
			if t == nil {
				continue
			}
			for _, r := range t.RowPolicies {
				out = append(out, Published{Kind: KindRowFilter, Schema: schema, Table: table, Name: r.Name, Mode: r.Mode, Subjects: r.To, Expression: r.Using})
			}
			for _, column := range slices.Sorted(maps.Keys(t.ColumnMasks)) {
				for _, mk := range t.ColumnMasks[column] {
					out = append(out, Published{Kind: KindColumnMask, Schema: schema, Table: table, Column: column, Name: mk.Name, Priority: mk.Priority, Subjects: mk.To, Expression: mk.Expression})
				}
			}
		}
	}
	return out
}

// identity is what ties a policy to itself across two states: its table, kind,
// column and name. Renaming a policy is a removal and an addition.
func (p Published) identity() string {
	b, _ := json.Marshal([]string{p.Schema, p.Table, string(p.Kind), p.Column, p.Name})
	return string(b)
}

// subjectKeys is a policy's subjects as a sorted list, so listing them in
// another order is not a change.
func subjectKeys(subjects []Subject) []string {
	keys := make([]string, 0, len(subjects))
	for _, s := range subjects {
		s.Except = slices.Clone(s.Except)
		slices.SortFunc(s.Except, func(a, b Subject) int { return strings.Compare(subjectJSON(a), subjectJSON(b)) })
		keys = append(keys, subjectJSON(s))
	}
	slices.Sort(keys)
	return keys
}

func subjectJSON(s Subject) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func changedFields(a, b Published) []string {
	var fields []string
	if a.Mode != b.Mode {
		fields = append(fields, FieldMode)
	}
	if a.Priority != b.Priority {
		fields = append(fields, FieldPriority)
	}
	if !slices.Equal(subjectKeys(a.Subjects), subjectKeys(b.Subjects)) {
		fields = append(fields, FieldSubjects)
	}
	if a.Expression != b.Expression {
		fields = append(fields, FieldExpression)
	}
	if a.Tag != b.Tag {
		fields = append(fields, FieldTag)
	}
	if a.Template != b.Template || a.ConstantValue != b.ConstantValue ||
		a.KeepCharacters != b.KeepCharacters || a.KeepFrom != b.KeepFrom {
		fields = append(fields, FieldTemplate)
	}
	return fields
}

// DiffCatalog lists what differs between two states of one catalog: the
// policies added, removed and changed, ordered like PoliciesOf. A catalog
// without tables has no names to compare. The result is empty when nothing
// differs.
func DiffCatalog(from, to CatalogContent) CatalogChange {
	before := map[string]Published{}
	for _, p := range PoliciesOf(from) {
		before[p.identity()] = p
	}
	var out CatalogChange
	seen := map[string]bool{}
	for _, p := range PoliciesOf(to) {
		id := p.identity()
		seen[id] = true
		old, ok := before[id]
		if !ok {
			after := p
			out.Policies = append(out.Policies, PolicyChange{Change: ChangeAdded, After: &after})
			continue
		}
		if fields := changedFields(old, p); len(fields) > 0 {
			b, a := old, p
			out.Policies = append(out.Policies, PolicyChange{Change: ChangeChanged, Before: &b, After: &a, Fields: fields})
		}
	}
	for _, p := range PoliciesOf(from) {
		if !seen[p.identity()] {
			gone := p
			out.Policies = append(out.Policies, PolicyChange{Change: ChangeRemoved, Before: &gone})
		}
	}
	if from.HasPolicies() && to.HasPolicies() && !slices.Equal(normalNames(from.Names), normalNames(to.Names)) {
		out.NamesFrom, out.NamesTo, out.namesMoved = normalNames(from.Names), normalNames(to.Names), true
	}
	a, _ := json.Marshal(from.Rego)
	b, _ := json.Marshal(to.Rego)
	if a != nil && b != nil && string(a) != string(b) {
		out.regoMoved = true
	}
	if from.RegoAllow != to.RegoAllow {
		out.regoMoved = true
	}
	return out
}

// Empty reports whether the catalog did not change.
func (c CatalogChange) Empty() bool { return len(c.Policies) == 0 && !c.namesMoved && !c.regoMoved }

// DiffContent lists every catalog that differs between two states, by
// catalog id.
func DiffContent(from, to map[string]CatalogContent) []CatalogChange {
	keys := map[string]bool{}
	for k := range from {
		keys[k] = true
	}
	for k := range to {
		keys[k] = true
	}
	var out []CatalogChange
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		id, err := uuid.Parse(key)
		if err != nil {
			continue
		}
		change := DiffCatalog(from[key], to[key])
		if change.Empty() {
			continue
		}
		change.CatalogID = id
		out = append(out, change)
	}
	return out
}

// ReviewToken names the change from one state of the catalogs to another, so
// publishing or rolling back can refuse a change that is not the one a person
// read. It covers the policies and names only: the subject map is rebuilt at
// every publish and is not part of what was reviewed.
func ReviewToken(from, to map[string]CatalogContent) string {
	h := sha256.New()
	for _, side := range []map[string]CatalogContent{from, to} {
		var buf bytes.Buffer
		for _, key := range slices.Sorted(maps.Keys(side)) {
			c := side[key]
			if !c.HasPolicies() {
				continue
			}
			raw, _ := json.Marshal(c)
			buf.WriteString(key)
			buf.Write(raw)
			buf.WriteByte('\n')
		}
		sum := sha256.Sum256(buf.Bytes())
		h.Write(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}
