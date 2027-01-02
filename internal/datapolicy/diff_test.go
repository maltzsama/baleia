package datapolicy

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func catalogOf(t *testing.T, names []string, policies ...Policy) CatalogContent {
	t.Helper()
	return CatalogContentOf(names, policies, nil)
}

func filter(name, using string, subjects ...Subject) Policy {
	return Policy{Name: name, Kind: KindRowFilter, Mode: ModePermissive, State: StateEnabled, Validation: ValidationValid,
		Target: Target{Schema: "sales", Table: "orders"}, Subjects: subjects, Compiled: using}
}

func mask(name string, priority int32, expr string, subjects ...Subject) Policy {
	return Policy{Name: name, Kind: KindColumnMask, Priority: priority, State: StateEnabled, Validation: ValidationValid,
		Target: Target{Schema: "sales", Table: "orders", Column: "email"}, Subjects: subjects, Compiled: expr}
}

func TestDiffCatalog(t *testing.T) {
	t.Parallel()
	ana, bo := Subject{User: uuid.NewString()}, Subject{User: uuid.NewString()}
	from := catalogOf(t, []string{"lake"},
		filter("eu", "region = 'EU'", ana), filter("old", "false", ana), mask("hide", 1, "'***'", Subject{Everyone: true}))
	to := catalogOf(t, []string{"lake"},
		filter("eu", "region = 'EU' AND vip", ana, bo), filter("new", "true", bo), mask("hide", 1, "'***'", Subject{Everyone: true}))

	got := DiffCatalog(from, to)
	type row struct {
		change Change
		name   string
		fields []string
	}
	var rows []row
	for _, c := range got.Policies {
		p := c.After
		if p == nil {
			p = c.Before
		}
		rows = append(rows, row{c.Change, p.Name, c.Fields})
	}
	want := []row{
		{ChangeChanged, "eu", []string{FieldSubjects, FieldExpression}},
		{ChangeAdded, "new", nil},
		{ChangeRemoved, "old", nil},
	}
	if len(rows) != len(want) {
		t.Fatalf("changes = %+v, want %+v", rows, want)
	}
	for i := range want {
		if rows[i].change != want[i].change || rows[i].name != want[i].name || !slices.Equal(rows[i].fields, want[i].fields) {
			t.Fatalf("change %d = %+v, want %+v", i, rows[i], want[i])
		}
	}
	if got.Policies[0].Before.Expression != "region = 'EU'" || got.Policies[0].After.Expression != "region = 'EU' AND vip" {
		t.Fatalf("a changed policy carries both sides: %+v", got.Policies[0])
	}
}

// TestDiffCatalog_TagMaskDeclaration: a mask by tag is part of the revision
// diff even when it matches no column, because its declaration still decides
// which future columns it covers.
func TestDiffCatalog_TagMaskDeclaration(t *testing.T) {
	t.Parallel()
	catalogID := uuid.New()
	tagPolicy := func(tag string, template MaskTemplate, constant string) Policy {
		p := validTagMask()
		p.ID = uuid.New()
		p.Name = "mask-pii"
		p.Target = Target{CatalogID: catalogID, Tag: tag}
		p.Priority = 1
		p.Template, p.ConstantValue = template, constant
		p.Validation, p.State = ValidationValid, StateEnabled
		return p
	}
	from := catalogOf(t, []string{"lake"}, tagPolicy("pii", MaskTemplateConstant, "***"))
	to := catalogOf(t, []string{"lake"}, tagPolicy("secret", MaskTemplateConstant, "***"))
	if !tablesEqual(from.Tables, to.Tables) {
		t.Fatalf("expanded tables differ with no matching columns: %+v vs %+v", from.Tables, to.Tables)
	}
	got := DiffCatalog(from, to)
	if len(got.Policies) != 1 || got.Policies[0].Change != ChangeChanged {
		t.Fatalf("diff = %+v, want the tag mask changed", got.Policies)
	}
	after := got.Policies[0].After
	if after == nil || after.Kind != KindTagMask || after.Tag != "secret" ||
		!slices.Equal(got.Policies[0].Fields, []string{FieldTag}) {
		t.Fatalf("change = %+v, want the tag field changed", got.Policies[0])
	}

	// A template change is its own field, and an added tag mask with no match
	// is still listed.
	template := catalogOf(t, []string{"lake"}, tagPolicy("secret", MaskTemplateSHA256, ""))
	got = DiffCatalog(to, template)
	if len(got.Policies) != 1 || !slices.Equal(got.Policies[0].Fields, []string{FieldTemplate}) {
		t.Fatalf("template diff = %+v, want the template field changed", got.Policies)
	}
	added := DiffCatalog(CatalogContent{}, from)
	if len(added.Policies) != 1 || added.Policies[0].Change != ChangeAdded || added.Policies[0].After.Kind != KindTagMask {
		t.Fatalf("added diff = %+v, want the tag mask added", added.Policies)
	}
}

func TestDiffCatalog_Nothing(t *testing.T) {
	t.Parallel()
	ana, bo := Subject{User: uuid.NewString()}, Subject{User: uuid.NewString()}
	a := catalogOf(t, []string{"lake"}, filter("eu", "x", ana, bo))
	// Listing subjects in another order is not a change.
	b := catalogOf(t, []string{"lake"}, filter("eu", "x", bo, ana))
	if d := DiffCatalog(a, b); !d.Empty() {
		t.Fatalf("diff = %+v, want none", d)
	}
	if d := DiffCatalog(CatalogContent{}, CatalogContent{}); !d.Empty() {
		t.Fatalf("diff of nothing = %+v", d)
	}
}

func TestDiffCatalog_MaskPriorityModeAndNames(t *testing.T) {
	t.Parallel()
	everyone := Subject{Everyone: true}
	from := catalogOf(t, []string{"lake"}, mask("hide", 1, "'***'", everyone), filter("eu", "x", everyone))
	to := catalogOf(t, []string{"lake_v2"}, mask("hide", 2, "'***'", everyone), func() Policy {
		p := filter("eu", "x", everyone)
		p.Mode = ModeRestrictive
		return p
	}())
	d := DiffCatalog(from, to)
	if len(d.Policies) != 2 || d.Empty() {
		t.Fatalf("diff = %+v", d)
	}
	fields := map[string][]string{}
	for _, c := range d.Policies {
		fields[c.After.Name] = c.Fields
	}
	if !slices.Equal(fields["hide"], []string{FieldPriority}) || !slices.Equal(fields["eu"], []string{FieldMode}) {
		t.Fatalf("fields = %v", fields)
	}
	if !slices.Equal(d.NamesFrom, []string{"lake"}) || !slices.Equal(d.NamesTo, []string{"lake_v2"}) {
		t.Fatalf("names = %v -> %v", d.NamesFrom, d.NamesTo)
	}
}

func TestDiffContent(t *testing.T) {
	t.Parallel()
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	ana := Subject{User: uuid.NewString()}
	from := map[string]CatalogContent{
		a.String(): catalogOf(t, []string{"a"}, filter("eu", "x", ana)),
		b.String(): catalogOf(t, []string{"b"}, filter("eu", "x", ana)),
	}
	to := map[string]CatalogContent{
		b.String(): catalogOf(t, []string{"b"}, filter("eu", "x", ana)),
		c.String(): catalogOf(t, []string{"c"}, filter("eu", "x", ana)),
	}
	got := DiffContent(from, to)
	ids := []uuid.UUID{}
	for _, d := range got {
		ids = append(ids, d.CatalogID)
	}
	want := []uuid.UUID{a, c}
	slices.SortFunc(want, func(x, y uuid.UUID) int { return slices.Compare(x[:], y[:]) })
	if !slices.Equal(ids, want) {
		t.Fatalf("changed catalogs = %v, want %v", ids, want)
	}
	for _, d := range got {
		if d.CatalogID == a && (len(d.Policies) != 1 || d.Policies[0].Change != ChangeRemoved) {
			t.Fatalf("a removed catalog removes its policies: %+v", d)
		}
		if d.CatalogID == c && (len(d.Policies) != 1 || d.Policies[0].Change != ChangeAdded) {
			t.Fatalf("an added catalog adds its policies: %+v", d)
		}
	}
}

func TestReviewToken(t *testing.T) {
	t.Parallel()
	id := uuid.NewString()
	ana := Subject{User: uuid.NewString()}
	from := map[string]CatalogContent{id: catalogOf(t, []string{"lake"}, filter("eu", "x", ana))}
	to := map[string]CatalogContent{id: catalogOf(t, []string{"lake"}, filter("eu", "y", ana))}
	token := ReviewToken(from, to)
	if token != ReviewToken(from, to) {
		t.Fatal("the token is not stable")
	}
	other := map[string]CatalogContent{id: catalogOf(t, []string{"lake"}, filter("eu", "z", ana))}
	if token == ReviewToken(from, other) || token == ReviewToken(other, to) {
		t.Fatal("a different change has the same token")
	}
	// A catalog without tables is a catalog that is not there.
	if ReviewToken(map[string]CatalogContent{id: {Names: []string{"x"}}}, to) != ReviewToken(nil, to) {
		t.Fatal("an empty catalog counts as absent")
	}
}

func TestPublisher_PublishCatalogReviewed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.policies[sales] = publishedPolicies(sales)
	by := uuid.New()

	// What a reader sees: nothing published yet, the draft to publish.
	after, has := CatalogAfter([]string{"lake"}, store.policies[sales], nil)
	if !has {
		t.Fatal("the draft has policies")
	}
	review := CatalogReview(sales, CatalogContent{}, after)

	// The draft changes while it is being read: the publish is refused and
	// nothing is stored.
	changed := publishedPolicies(sales)
	changed[0].Compiled = "region = 'US'"
	store.policies[sales] = changed
	if _, err := p.PublishCatalogReviewed(ctx, sales, []string{"lake"}, ViewInspection{}, by, review); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("a changed draft = %v, want ErrReviewStale", err)
	}
	if len(store.revisions) != 0 {
		t.Fatal("a refused publish stored a revision")
	}

	// Read again, the same change publishes.
	after, _ = CatalogAfter([]string{"lake"}, store.policies[sales], nil)
	review = CatalogReview(sales, CatalogContent{}, after)
	first, err := p.PublishCatalogReviewed(ctx, sales, []string{"lake"}, ViewInspection{}, by, review)
	if err != nil {
		t.Fatalf("publish the reviewed change: %v", err)
	}

	// Another catalog published in between does not void this review.
	hr := uuid.New()
	store.policies[hr] = publishedPolicies(hr)
	if _, err := p.PublishCatalog(ctx, hr, []string{"hr"}, ViewInspection{}, by); err != nil {
		t.Fatal(err)
	}
	store.policies[sales] = nil
	review = CatalogReview(sales, after, CatalogContent{})
	if _, err := p.PublishCatalogReviewed(ctx, sales, []string{"lake"}, ViewInspection{}, by, review); err != nil {
		t.Fatalf("a review of removing the catalog's policies: %v", err)
	}
	// The same review no longer matches once the catalog has nothing published.
	store.policies[sales] = nil
	if _, err := p.PublishCatalogReviewed(ctx, sales, []string{"lake"}, ViewInspection{}, by, review); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("a review of a change already made = %v, want ErrReviewStale", err)
	}
	_ = first
}

func TestPublisher_RollbackPreviewAndReview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, objects := newMemStore(), &memObjects{}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newPublisher(t, store, objects, &now)
	sales := uuid.New()
	store.policies[sales] = publishedPolicies(sales)
	by := uuid.New()
	first, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, by)
	if err != nil {
		t.Fatal(err)
	}
	store.policies[sales] = nil
	if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, by); err != nil {
		t.Fatal(err)
	}
	names := func(context.Context, uuid.UUID) ([]string, error) { return []string{"lake_v2"}, nil }

	from, to, review, err := p.RollbackPreview(ctx, first.ID, names)
	if err != nil {
		t.Fatalf("RollbackPreview: %v", err)
	}
	if len(from) != 0 || len(to) != 1 || !slices.Equal(to[sales.String()].Names, []string{"lake_v2"}) {
		t.Fatalf("preview from %v to %v", from, to)
	}
	if d := DiffContent(from, to); len(d) != 1 || len(d[0].Policies) != 2 {
		t.Fatalf("diff = %+v, want the two enabled policies added", d)
	}
	if _, _, _, err := p.RollbackPreview(ctx, uuid.New(), names); !errors.Is(err, ErrNotFound) {
		t.Fatalf("preview of an unknown revision = %v", err)
	}

	// The published revision changes while the preview is read.
	store.policies[sales] = publishedPolicies(sales)
	if _, err := p.PublishCatalog(ctx, sales, []string{"lake"}, ViewInspection{}, by); err != nil {
		t.Fatal(err)
	}
	if _, err := p.RollbackReviewed(ctx, first.ID, ViewInspection{}, by, names, review); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("rollback after the published revision changed = %v, want ErrReviewStale", err)
	}
	_, _, review, err = p.RollbackPreview(ctx, first.ID, names)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.RollbackReviewed(ctx, first.ID, ViewInspection{}, by, names, review); err != nil {
		t.Fatalf("rollback of the reviewed change: %v", err)
	}
}
