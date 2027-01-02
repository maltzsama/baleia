package datapolicy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func validTagMask() Policy {
	return Policy{
		Name:          "mask-pii",
		Kind:          KindTagMask,
		Target:        Target{CatalogID: uuid.New(), Tag: "PII"},
		Priority:      10,
		Subjects:      []Subject{{Everyone: true}},
		Template:      MaskTemplateConstant,
		ConstantValue: "***",
	}
}

func TestPolicy_TagMaskNormalizeAndValidate(t *testing.T) {
	t.Parallel()
	p := validTagMask()
	p.Expression = "should be dropped"
	p.KeepCharacters = 4
	p.KeepFrom = "start"
	p.Normalize()
	if p.Target.Tag != "pii" || p.Expression != "" || p.KeepCharacters != 0 || p.KeepFrom != "" || p.ConstantValue != "***" {
		t.Fatalf("Normalize = %+v", p)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("valid tag mask = %v", err)
	}

	noTags := validTagMask()
	noTags.Normalize()
	noTags.Target.Tag = ""
	noTags.Template = MaskTemplateNull
	noTags.ConstantValue = ""
	if err := noTags.Validate(); err != nil {
		t.Fatalf("no-tags mask = %v", err)
	}

	partial := validTagMask()
	partial.Template = MaskTemplatePartial
	partial.ConstantValue = ""
	partial.KeepCharacters = 2
	partial.Normalize()
	if err := partial.Validate(); err != nil {
		t.Fatalf("partial mask = %v", err)
	}
	if partial.KeepFrom != "end" {
		t.Fatalf("partial KeepFrom = %q, want the default end", partial.KeepFrom)
	}

	tests := []struct {
		name     string
		mutate   func(*Policy)
		expected []FieldError
	}{
		{"bad tag", func(p *Policy) { p.Target.Tag = "Has Space" }, []FieldError{{"tag", FieldInvalidFormat}}},
		{"tag with schema", func(p *Policy) { p.Target.Schema = "sales" }, []FieldError{{"schema", FieldNotAllowed}}},
		{"tag with table", func(p *Policy) { p.Target.Table = "orders" }, []FieldError{{"table", FieldNotAllowed}}},
		{"tag with column", func(p *Policy) { p.Target.Column = "email" }, []FieldError{{"column", FieldNotAllowed}}},
		{"tag with mode", func(p *Policy) { p.Mode = ModePermissive }, []FieldError{{"mode", FieldNotAllowed}}},
		{"tag without template", func(p *Policy) { p.Template = "" }, []FieldError{{"template", FieldRequired}}},
		{"tag custom template", func(p *Policy) { p.Template = MaskTemplateCustom }, []FieldError{{"template", FieldInvalidFormat}}},
		{"tag negative priority", func(p *Policy) { p.Priority = -1 }, []FieldError{{"priority", FieldOutOfRange}}},
		{"tag constant too long", func(p *Policy) { p.ConstantValue = strings.Repeat("x", MaxExpressionLength+1) }, []FieldError{{"constant_value", FieldTooLong}}},
		{"tag constant too long once quoted", func(p *Policy) { p.ConstantValue = strings.Repeat("'", MaxExpressionLength/2+1) }, []FieldError{{"constant_value", FieldTooLong}}},
		{"tag partial without keep", func(p *Policy) {
			p.Template, p.ConstantValue, p.KeepCharacters, p.KeepFrom = MaskTemplatePartial, "", 0, "end"
		}, []FieldError{{"keep_characters", FieldOutOfRange}}},
		{"tag partial bad side", func(p *Policy) {
			p.Template, p.ConstantValue, p.KeepCharacters, p.KeepFrom = MaskTemplatePartial, "", 2, "middle"
		}, []FieldError{{"keep_from", FieldInvalidFormat}}},
		{"column mask with tag", func(p *Policy) {
			*p = validMask()
			p.Target.Tag = "pii"
			p.Normalize()
		}, []FieldError{{"tag", FieldNotAllowed}}},
		{"column mask with options", func(p *Policy) {
			*p = validMask()
			p.ConstantValue = "x"
			p.Normalize()
		}, []FieldError{{"template_options", FieldNotAllowed}}},
		{"row filter with options", func(p *Policy) {
			*p = validRowFilter()
			p.KeepCharacters = 1
			p.Normalize()
		}, []FieldError{{"template_options", FieldNotAllowed}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := validTagMask()
			p.Normalize()
			tt.mutate(&p)
			err := p.Validate()
			var invalid *InvalidError
			if !errors.As(err, &invalid) {
				t.Fatalf("Validate = %v, want an *InvalidError", err)
			}
			if !slices.Equal(invalid.Fields, tt.expected) {
				t.Fatalf("Validate fields = %v, want %v", invalid.Fields, tt.expected)
			}
		})
	}
}

func TestPolicy_TagMaskWritesRefuseEverything(t *testing.T) {
	t.Parallel()
	p := Policy{Kind: KindTagMask}
	want := Writes{Insert: WriteRefused, Update: WriteRefused, Delete: WriteRefused, Merge: WriteRefused}
	if got := p.Writes(); got != want {
		t.Fatalf("Writes() = %+v, want %+v", got, want)
	}
}

func TestCatalogContentOf_TagMasks(t *testing.T) {
	t.Parallel()
	catalogID := uuid.New()
	columns := CatalogColumns{"sales": {"orders": {
		"email":  {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"},
		"card":   {Tags: []string{"contact", "pii"}, TypeSystem: "iceberg", NativeType: "string"},
		"amount": {Tags: nil, TypeSystem: "iceberg", NativeType: "long"},
		"name":   {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
	}}}
	explicit := validMask()
	explicit.ID = uuid.New()
	explicit.Name = "card-explicit"
	explicit.Target = Target{CatalogID: catalogID, Schema: "sales", Table: "orders", Column: "card"}
	explicit.Priority = 5
	explicit.Subjects = []Subject{{Group: "contractors"}}
	explicit.Expression = "'X'"
	explicit.Compiled = "'X'"
	explicit.Validation = ValidationValid
	explicit.State = StateEnabled

	pii := validTagMask()
	pii.ID = uuid.New()
	pii.Target.CatalogID = catalogID
	pii.Target.Tag = "pii"
	pii.Priority = 5
	pii.Template = MaskTemplateConstant
	pii.ConstantValue = "***"
	pii.Validation = ValidationValid
	pii.State = StateEnabled

	untagged := validTagMask()
	untagged.ID = uuid.New()
	untagged.Name = "hide-untagged"
	untagged.Target = Target{CatalogID: catalogID}
	untagged.Priority = 10
	untagged.Template = MaskTemplateNull
	untagged.ConstantValue = ""
	untagged.Validation = ValidationValid
	untagged.State = StateEnabled

	got := CatalogContentOf([]string{"lake"}, []Policy{explicit, pii, untagged}, columns)
	if !got.HasPolicies() || len(got.TagMasks) != 2 || got.TagMasks[0].Name != "hide-untagged" || got.TagMasks[1].Name != "mask-pii" {
		t.Fatalf("tag masks = %+v", got.TagMasks)
	}
	orders := got.Tables["sales"]["orders"]
	if orders == nil {
		t.Fatalf("tables = %+v", got.Tables)
	}
	masksOf := func(column string) []ColumnMask { return orders.ColumnMasks[column] }
	if m := masksOf("email"); len(m) != 1 || m[0].Name != "mask-pii" || m[0].Expression != "'***'" {
		t.Fatalf("email masks = %+v, want the pii tag mask", m)
	}
	// A mask on the column itself wins over the mask by tag for the subjects
	// it applies to, while the mask by tag still covers the others.
	cardMasks := masksOf("card")
	if len(cardMasks) != 2 {
		t.Fatalf("card masks = %+v, want the explicit mask and the tag mask", cardMasks)
	}
	var explicitMask, tagMask *ColumnMask
	for i := range cardMasks {
		switch cardMasks[i].Name {
		case "card-explicit":
			explicitMask = &cardMasks[i]
		case "mask-pii":
			tagMask = &cardMasks[i]
		}
	}
	if explicitMask == nil || tagMask == nil || explicitMask.Priority <= tagMask.Priority {
		t.Fatalf("card masks = %+v, want the explicit mask above the tag mask", cardMasks)
	}
	if got := PreviewCatalog(got, Identity{Groups: []string{"contractors"}}); len(got) != 1 || maskAt(got[0], "card") != "card-explicit='X'" {
		t.Fatalf("contractors preview = %+v, want the explicit mask", got)
	}
	if got := PreviewCatalog(got, Identity{}); len(got) != 1 || maskAt(got[0], "card") != "mask-pii='***'" {
		t.Fatalf("others preview = %+v, want the tag mask still applying", got)
	}
	// Columns with no tags get the no-tags mask; the template renders NULL.
	if m := masksOf("amount"); len(m) != 1 || m[0].Name != "hide-untagged" || m[0].Expression != "NULL" {
		t.Fatalf("amount masks = %+v", m)
	}
	if m := masksOf("name"); len(m) != 1 || m[0].Name != "hide-untagged" || m[0].Expression != "NULL" {
		t.Fatalf("name masks = %+v", m)
	}
	// A new column with no tags is masked too, without a publish.
	columns["sales"]["orders"]["phone"] = Column{Tags: nil, TypeSystem: "iceberg", NativeType: "string"}
	expanded := ExpandTagMasks(got, columns)
	if m := expanded.Tables["sales"]["orders"].ColumnMasks["phone"]; len(m) != 1 || m[0].Name != "hide-untagged" {
		t.Fatalf("phone masks = %+v, want the no-tags mask", m)
	}
	if m := expanded.Tables["sales"]["orders"].ColumnMasks["card"]; len(m) != 2 {
		t.Fatalf("explicit and tag masks lost on expand: %+v", m)
	}
}

// maskAt names the mask and expression applied to a column in a preview.
func maskAt(t TablePreview, column string) string {
	for _, m := range t.Masks {
		if m.Column == column {
			return m.Policy + "=" + m.Expression
		}
	}
	return ""
}

func TestIsCharacterType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		system, native string
		want           bool
	}{
		{"iceberg", "string", true},
		{"iceberg", "STRING", true},
		{"iceberg", "struct<charge: double>", false},
		{"iceberg", "list<string>", false},
		{"iceberg", "binary", false},
		{"iceberg", "decimal(10, 2)", false},
		{"iceberg", "long", false},
		{"trino", "varchar", true},
		{"trino", "varchar(20)", false},
		{"trino", "char(3)", false},
		{"trino", "varbinary", false},
		{"postgresql", "character varying", true},
		{"postgresql", "character varying(10)", false},
		{"postgresql", "text", true},
		{"postgresql", "character varying(10)[]", false},
		{"postgresql", "text[]", false},
		{"postgresql", "integer", false},
		{"", "string", false},
		{"mysql", "varchar(10)", false},
	}
	for _, tt := range tests {
		if got := isCharacter(tt.system, tt.native); got != tt.want {
			t.Errorf("isCharacter(%q, %q) = %v, want %v", tt.system, tt.native, got, tt.want)
		}
	}
}

func TestCatalogContentOf_TagMaskTemplatesAndTypes(t *testing.T) {
	t.Parallel()
	catalogID := uuid.New()
	columns := CatalogColumns{"s": {"t": {
		"name":   {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"},
		"amount": {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "long"},
		"email":  {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"},
	}}}
	mask := func(name string, priority int32, template MaskTemplate, keep int32, from string) Policy {
		return Policy{
			ID: uuid.New(), Name: name, Kind: KindTagMask,
			Target: Target{CatalogID: catalogID, Tag: "pii"}, Priority: priority,
			Subjects: []Subject{{Everyone: true}}, Template: template,
			KeepCharacters: keep, KeepFrom: from, Validation: ValidationValid, State: StateEnabled,
		}
	}
	got := CatalogContentOf([]string{"lake"}, []Policy{
		mask("partial-start", 1, MaskTemplatePartial, 2, "start"),
		mask("partial-end", 2, MaskTemplatePartial, 2, "end"),
		mask("hash", 3, MaskTemplateSHA256, 0, ""),
	}, columns)
	masks := got.Tables["s"]["t"].ColumnMasks
	if len(masks["name"]) != 3 {
		t.Fatalf("name masks = %+v, want all three tag masks", masks["name"])
	}
	byName := map[string]string{}
	for _, m := range masks["name"] {
		byName[m.Name] = m.Expression
	}
	if byName["partial-start"] != `CASE WHEN "name" IS NULL THEN NULL WHEN LENGTH("name") > 2 THEN CONCAT(SUBSTR("name", 1, 2), '***') ELSE '***' END` {
		t.Errorf("partial start = %q", byName["partial-start"])
	}
	if byName["partial-end"] != `CASE WHEN "name" IS NULL THEN NULL WHEN LENGTH("name") > 2 THEN CONCAT('***', SUBSTR("name", -2)) ELSE '***' END` {
		t.Errorf("partial end = %q", byName["partial-end"])
	}
	if byName["hash"] != `TO_HEX(SHA256(TO_UTF8("name")))` {
		t.Errorf("sha256 = %q", byName["hash"])
	}
	// Templates for character columns do not fit a numeric column: NULL.
	for _, m := range masks["amount"] {
		if m.Expression != "NULL" {
			t.Errorf("amount mask %s = %q, want NULL", m.Name, m.Expression)
		}
	}
	// Priority decides between two tags on one column.
	preview := PreviewCatalog(got, Identity{})
	if len(preview) != 1 || len(preview[0].Masks) != 3 {
		t.Fatalf("preview = %+v", preview)
	}
	for _, m := range preview[0].Masks {
		if m.Column == "name" && m.Policy != "hash" {
			t.Errorf("name mask = %+v, want the highest priority mask", m)
		}
	}
}

// TestCatalogContentOf_BoundedCharacterMaskIsNull: a varchar(n) or char(n)
// column gets NULL, because the template's expression could be wider than the
// column's type and fail at Trino.
func TestCatalogContentOf_BoundedCharacterMaskIsNull(t *testing.T) {
	t.Parallel()
	catalogID := uuid.New()
	columns := CatalogColumns{"s": {"t": {
		"short": {Tags: []string{"pii"}, TypeSystem: "trino", NativeType: "varchar(20)"},
	}}}
	p := Policy{
		ID: uuid.New(), Name: "mask-pii", Kind: KindTagMask,
		Target: Target{CatalogID: catalogID, Tag: "pii"}, Priority: 1,
		Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateSHA256,
		Validation: ValidationValid, State: StateEnabled,
	}
	got := CatalogContentOf([]string{"lake"}, []Policy{p}, columns)
	if m := got.Tables["s"]["t"].ColumnMasks["short"]; len(m) != 1 || m[0].Expression != "NULL" {
		t.Fatalf("short masks = %+v, want NULL for a bounded character type", m)
	}
}

func TestCatalogContentOf_NoTagsTemplateOnNumericColumn(t *testing.T) {
	t.Parallel()
	catalogID := uuid.New()
	columns := CatalogColumns{"s": {"t": {
		"amount": {Tags: nil, TypeSystem: "iceberg", NativeType: "long"},
		"name":   {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
	}}}
	p := Policy{
		ID: uuid.New(), Name: "hide", Kind: KindTagMask, Target: Target{CatalogID: catalogID},
		Priority: 1, Subjects: []Subject{{Everyone: true}}, Template: MaskTemplateConstant,
		ConstantValue: "***", Validation: ValidationValid, State: StateEnabled,
	}
	got := CatalogContentOf([]string{"lake"}, []Policy{p}, columns)
	m := got.Tables["s"]["t"].ColumnMasks
	if got := m["amount"][0].Expression; got != "NULL" {
		t.Fatalf("amount = %q, want NULL for a constant template on a numeric column", got)
	}
	if got := m["name"][0].Expression; got != "'***'" {
		t.Fatalf("name = %q, want '***'", got)
	}
}

func TestCatalogContentOf_TagMaskMatchesNoColumnStillPolicied(t *testing.T) {
	t.Parallel()
	p := validTagMask()
	p.Target.Tag = "nowhere"
	p.Validation, p.State = ValidationValid, StateEnabled
	got := CatalogContentOf([]string{"lake"}, []Policy{p}, CatalogColumns{})
	if !got.HasPolicies() || len(got.TagMasks) != 1 || len(got.Tables) != 0 {
		t.Fatalf("content = %+v, want a policied catalog with no expanded masks", got)
	}
	// The tag mask stays when its tag matches nothing yet.
	if expanded := ExpandTagMasks(got, CatalogColumns{}); !expanded.HasPolicies() || len(expanded.TagMasks) != 1 {
		t.Fatalf("expanded = %+v", expanded)
	}
}

// TestAddTagMasks_ExplicitAndTagKeepEverySubject: a mask by tag keeps covering
// the subjects an explicit mask on the column does not name, and the explicit
// mask wins for the subjects it names whatever the authored priorities.
func TestAddTagMasks_ExplicitAndTagKeepEverySubject(t *testing.T) {
	t.Parallel()
	catalogID := uuid.New()
	columns := CatalogColumns{"s": {"t": {
		"card": {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"},
	}}}
	explicit := validMask()
	explicit.ID, explicit.Name = uuid.New(), "card-contractors"
	explicit.Target = Target{CatalogID: catalogID, Schema: "s", Table: "t", Column: "card"}
	explicit.Priority = 1
	explicit.Subjects = []Subject{{Group: "contractors"}}
	explicit.Expression, explicit.Compiled = "'X'", "'X'"
	explicit.Validation, explicit.State = ValidationValid, StateEnabled
	pii := validTagMask()
	pii.ID, pii.Name = uuid.New(), "mask-pii"
	pii.Target = Target{CatalogID: catalogID, Tag: "pii"}
	pii.Priority = 100
	pii.Subjects = []Subject{{Everyone: true}}
	pii.Validation, pii.State = ValidationValid, StateEnabled
	got := CatalogContentOf([]string{"lake"}, []Policy{explicit, pii}, columns)
	masks := got.Tables["s"]["t"].ColumnMasks["card"]
	if len(masks) != 2 {
		t.Fatalf("card masks = %+v, want both", masks)
	}
	byName := map[string]ColumnMask{}
	for _, m := range masks {
		byName[m.Name] = m
	}
	if !(byName["card-contractors"].Priority > byName["mask-pii"].Priority) {
		t.Fatalf("priorities = %d and %d, want the explicit mask above the tag mask", byName["card-contractors"].Priority, byName["mask-pii"].Priority)
	}
	twoTags := []Policy{pii}
	other := validTagMask()
	other.ID, other.Name = uuid.New(), "mask-contact"
	other.Target = Target{CatalogID: catalogID, Tag: "contact"}
	other.Priority = 50
	other.Subjects = []Subject{{Everyone: true}}
	other.Validation, other.State = ValidationValid, StateEnabled
	twoTags = append(twoTags, other)
	columns["s"]["t"]["card"] = Column{Tags: []string{"contact", "pii"}, TypeSystem: "iceberg", NativeType: "string"}
	got = CatalogContentOf([]string{"lake"}, append([]Policy{explicit}, twoTags...), columns)
	masks = got.Tables["s"]["t"].ColumnMasks["card"]
	if len(masks) != 3 {
		t.Fatalf("card masks = %+v, want the explicit mask and both tags", masks)
	}
	if got := PreviewCatalog(got, Identity{Groups: []string{"contractors"}}); maskAt(got[0], "card") != "card-contractors='X'" {
		t.Fatalf("contractors preview = %+v, want the explicit mask", got)
	}
	if got := PreviewCatalog(got, Identity{}); maskAt(got[0], "card") != "mask-pii='***'" {
		t.Fatalf("others preview = %+v, want the higher tag mask", got)
	}
}

func TestExpandTagMasks_ReplacesPreviousExpansion(t *testing.T) {
	t.Parallel()
	catalogID := uuid.New()
	columns := CatalogColumns{"s": {"t": {
		"email": {Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"},
		"name":  {Tags: nil, TypeSystem: "iceberg", NativeType: "string"},
	}}}
	p := validTagMask()
	p.Target.CatalogID = catalogID
	p.Target.Tag = "pii"
	p.Validation, p.State = ValidationValid, StateEnabled
	row := Policy{
		ID: uuid.New(), Name: "br", Kind: KindRowFilter, Target: Target{CatalogID: catalogID, Schema: "s", Table: "t"},
		Mode: ModePermissive, Subjects: []Subject{{Everyone: true}}, Expression: "region = 'BR'", Compiled: "region = 'BR'",
		Validation: ValidationValid, State: StateEnabled,
	}
	got := CatalogContentOf([]string{"lake"}, []Policy{row, p}, columns)
	if len(got.Tables["s"]["t"].ColumnMasks["email"]) != 1 {
		t.Fatalf("initial = %+v", got.Tables)
	}

	// The tag is removed from email and added to name.
	columns["s"]["t"]["email"] = Column{Tags: nil, TypeSystem: "iceberg", NativeType: "string"}
	columns["s"]["t"]["name"] = Column{Tags: []string{"pii"}, TypeSystem: "iceberg", NativeType: "string"}
	expanded := ExpandTagMasks(got, columns)
	if len(expanded.Tables["s"]["t"].ColumnMasks["email"]) != 0 {
		t.Fatalf("email still masked: %+v", expanded.Tables["s"]["t"].ColumnMasks["email"])
	}
	if m := expanded.Tables["s"]["t"].ColumnMasks["name"]; len(m) != 1 || m[0].Name != "mask-pii" {
		t.Fatalf("name masks = %+v", m)
	}
	if len(expanded.Tables["s"]["t"].RowPolicies) != 1 {
		t.Fatalf("row policy lost: %+v", expanded.Tables["s"]["t"].RowPolicies)
	}
	// The original content was not mutated.
	if len(got.Tables["s"]["t"].ColumnMasks["email"]) != 1 || len(got.Tables["s"]["t"].ColumnMasks["name"]) != 0 {
		t.Fatalf("original tables mutated: %+v", got.Tables["s"]["t"].ColumnMasks)
	}

	// Removing the tag leaves the table with only its row policy.
	columns["s"]["t"]["name"] = Column{Tags: nil, TypeSystem: "iceberg", NativeType: "string"}
	empty := ExpandTagMasks(got, columns)
	if len(empty.Tables["s"]["t"].ColumnMasks) != 0 || len(empty.Tables["s"]["t"].RowPolicies) != 1 {
		t.Fatalf("after untagging = %+v", empty.Tables["s"]["t"])
	}
}

func TestPublishProblems_TagMasks(t *testing.T) {
	t.Parallel()
	catalog := uuid.New()
	catalogID := func(n byte) uuid.UUID {
		id := uuid.Nil
		id[len(id)-1] = n
		return id
	}
	tagMask := func(id uuid.UUID, name string, priority int32) Policy {
		p := validTagMask()
		p.ID = id
		p.Name = name
		p.Target.CatalogID = catalog
		p.Priority = priority
		p.Template = MaskTemplateNull
		p.ConstantValue = ""
		p.Validation, p.State = ValidationValid, StateEnabled
		return p
	}
	columnMask := func(id uuid.UUID, name string) Policy {
		p := validMask()
		p.ID = id
		p.Name = name
		p.Target = Target{CatalogID: catalog, Schema: "sales", Table: "orders", Column: "email"}
		p.Validation, p.State = ValidationValid, StateEnabled
		return p
	}
	wantProblems := func(t *testing.T, problems []Problem, want []Problem) {
		t.Helper()
		if !slices.Equal(problems, want) {
			t.Fatalf("problems = %+v, want %+v", problems, want)
		}
	}

	// Separate policies: one gets the duplicate priority, the other the
	// duplicate name.
	first := tagMask(catalogID(1), "a", 5)
	second := tagMask(catalogID(2), "b", 5)
	other := columnMask(catalogID(3), "a")
	wantProblems(t, PublishProblems([]Policy{first, second, other}), []Problem{
		{PolicyID: second.ID, Code: ProblemDuplicatePriority, Detail: fmt.Sprintf("priority 5 is also used by %s", first.ID)},
		{PolicyID: other.ID, Code: ProblemDuplicateName, Detail: "a"},
	})

	// One policy can carry both problems: the tag mask sorts after the column
	// mask's name clash and after the first tag mask's priority.
	col := columnMask(catalogID(1), "dup")
	t0 := tagMask(catalogID(2), "other", 5)
	t1 := tagMask(catalogID(3), "dup", 5)
	wantProblems(t, PublishProblems([]Policy{col, t0, t1}), []Problem{
		{PolicyID: t1.ID, Code: ProblemDuplicatePriority, Detail: fmt.Sprintf("priority 5 is also used by %s", t0.ID)},
		{PolicyID: t1.ID, Code: ProblemDuplicateName, Detail: "dup"},
	})

	// Same priority and name in another catalog is fine.
	otherCatalog := tagMask(catalogID(4), "a", 5)
	otherCatalog.Target.CatalogID = uuid.New()
	wantProblems(t, PublishProblems([]Policy{first, otherCatalog}), nil)
}
