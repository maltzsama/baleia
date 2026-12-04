package datapolicy

import (
	"cmp"
	"slices"
	"strings"
)

// Identity is who a preview speaks for: the references the policies can name
// them by. It never carries credentials, and a preview never runs as it.
type Identity struct {
	User           string
	ServiceAccount string
	Teams          []string
	Groups         []string
}

// named mirrors core.rego's named: a reference naming a user, team, group or
// service account.
func (i Identity) named(ref Subject) bool {
	switch {
	case ref.User != "":
		return ref.User == i.User
	case ref.Team != "":
		return slices.Contains(i.Teams, ref.Team)
	case ref.Group != "":
		return slices.Contains(i.Groups, ref.Group)
	case ref.ServiceAccount != "":
		return ref.ServiceAccount == i.ServiceAccount
	}
	return false
}

// matches mirrors core.rego's matches: a named reference, or "everyone" unless
// one of its exceptions names the identity.
func (i Identity) matches(ref Subject) bool {
	if i.named(ref) {
		return true
	}
	if !ref.Everyone {
		return false
	}
	return !slices.ContainsFunc(ref.Except, i.named)
}

func (i Identity) applies(to []Subject) bool {
	return slices.ContainsFunc(to, i.matches)
}

// RowEffect is what a table's row policies do for an identity.
type RowEffect string

const (
	// RowsUnfiltered: the table has no row policy.
	RowsUnfiltered RowEffect = "unfiltered"
	// RowsFiltered: the identity sees the rows its filter keeps.
	RowsFiltered RowEffect = "filtered"
	// RowsNone: the table has row policies and none grants the identity a
	// row, so it sees none (default deny, ADR 0028).
	RowsNone RowEffect = "none"
)

// MaskPreview is the mask that applies to one column.
type MaskPreview struct {
	Column     string
	Expression string
	Policy     string
	// Shadowed names the other masks that match, which a higher priority hides.
	Shadowed []string
	// Conflict: several masks match at the highest priority. The engine cannot
	// choose one and fails the query, and a publish is refused (duplicate_priority).
	// Expression is empty, Policy is the first of them and Shadowed the others.
	Conflict bool
}

// TablePreview is what the published rules do to one table for an identity.
type TablePreview struct {
	Schema string
	Table  string
	Rows   RowEffect
	// Filter is the expression the engine receives, built as core.rego builds
	// it: (p1 OR p2 ...) AND r1 AND r2 ... Empty unless Rows is filtered or none.
	Filter string
	// Policies names the row policies that apply.
	Policies []string
	Masks    []MaskPreview
}

// PreviewCatalog evaluates a catalog's content for an identity, table by table,
// the way the enforcing Rego does (deploy/opa/baleia/core). It reads no data:
// it works on the policies alone. Tables on which nothing applies and nothing
// is filtered are left out. The result is ordered by schema and table.
func PreviewCatalog(c CatalogContent, id Identity) []TablePreview {
	var out []TablePreview
	for schema, tables := range c.Tables {
		for table, t := range tables {
			if t == nil {
				continue
			}
			p := TablePreview{Schema: schema, Table: table, Rows: RowsUnfiltered, Masks: []MaskPreview{}}
			if len(t.RowPolicies) > 0 {
				var permissive, restrictive []string
				for _, r := range t.RowPolicies {
					if !id.applies(r.To) {
						continue
					}
					p.Policies = append(p.Policies, r.Name)
					if r.Mode == ModeRestrictive {
						restrictive = append(restrictive, "("+r.Using+")")
					} else {
						permissive = append(permissive, "("+r.Using+")")
					}
				}
				grant := "false"
				if len(permissive) > 0 {
					grant = "(" + strings.Join(permissive, " OR ") + ")"
					p.Rows = RowsFiltered
				} else {
					p.Rows = RowsNone
				}
				p.Filter = strings.Join(append([]string{grant}, restrictive...), " AND ")
			}
			for column, masks := range t.ColumnMasks {
				var matching []ColumnMask
				for _, m := range masks {
					if id.applies(m.To) {
						matching = append(matching, m)
					}
				}
				if len(matching) == 0 {
					continue
				}
				slices.SortStableFunc(matching, func(a, b ColumnMask) int { return int(b.Priority) - int(a.Priority) })
				mask := MaskPreview{Column: column, Expression: matching[0].Expression, Policy: matching[0].Name}
				for _, other := range matching[1:] {
					mask.Shadowed = append(mask.Shadowed, other.Name)
				}
				if len(matching) > 1 && matching[1].Priority == matching[0].Priority {
					mask.Conflict, mask.Expression = true, ""
				}
				p.Masks = append(p.Masks, mask)
			}
			if p.Rows == RowsUnfiltered && len(p.Masks) == 0 {
				continue
			}
			slices.SortFunc(p.Masks, func(a, b MaskPreview) int { return strings.Compare(a.Column, b.Column) })
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b TablePreview) int {
		// Schema and table apart: "a.b" + "c" and "a" + "b.c" are different tables.
		return cmp.Or(strings.Compare(a.Schema, b.Schema), strings.Compare(a.Table, b.Table))
	})
	return out
}

// ReferencedGroups lists the identity-provider groups a catalog's policies
// name, sorted. A preview cannot tell whether someone belongs to them (their
// membership is read at sign-in, not here), so it offers these as assumptions.
func ReferencedGroups(c CatalogContent) []string {
	seen := map[string]bool{}
	var visit func(s Subject)
	visit = func(s Subject) {
		if s.Group != "" {
			seen[s.Group] = true
		}
		for _, e := range s.Except {
			visit(e)
		}
	}
	for _, tables := range c.Tables {
		for _, t := range tables {
			if t == nil {
				continue
			}
			for _, r := range t.RowPolicies {
				for _, s := range r.To {
					visit(s)
				}
			}
			for _, masks := range t.ColumnMasks {
				for _, m := range masks {
					for _, s := range m.To {
						visit(s)
					}
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for g := range seen {
		out = append(out, g)
	}
	slices.Sort(out)
	return out
}

// ValidatePreviewSubject checks the subject of a preview: exactly one named
// user, team, group or service account, or everyone, with no exceptions.
func ValidatePreviewSubject(s Subject) error {
	if len(s.Except) > 0 {
		return errSubjectInvalid
	}
	return validateSubjects([]Subject{s})
}

// IdentityOf is the identity a subject stands for, given the teams a user
// belongs to and the groups assumed for it. A team or group subject is a member
// of itself; everyone is no one in particular.
func IdentityOf(s Subject, userTeams, assumedGroups []string) Identity {
	id := Identity{Teams: slices.Clone(userTeams), Groups: slices.Clone(assumedGroups)}
	switch {
	case s.User != "":
		id.User = s.User
	case s.ServiceAccount != "":
		id.ServiceAccount = s.ServiceAccount
	case s.Team != "":
		id.Teams = append(id.Teams, s.Team)
	case s.Group != "":
		id.Groups = append(id.Groups, s.Group)
	}
	return id
}
