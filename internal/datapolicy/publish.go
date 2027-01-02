package datapolicy

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// PublishStore is the part of the store publication needs; *repo.DataPolicies
// implements it.
type PublishStore interface {
	ListByCatalog(ctx context.Context, catalogID uuid.UUID) ([]Policy, error)
	GetRego(ctx context.Context, catalogID uuid.UUID) (RegoDraft, error)
	PublishedRevision(ctx context.Context) (Revision, error)
	PublishRevision(ctx context.Context, rev Revision, base uuid.UUID) (Revision, error)
	GetRevision(ctx context.Context, id uuid.UUID) (Revision, error)
	ListSubjectSources(ctx context.Context) ([]SubjectSource, error)
	// ListColumnTags returns the column tags of the given catalogs, keyed by
	// catalog id: catalog → schema → table → column name → tags (ADR 0033). A
	// tag value Baleia cannot read is left out.
	ListColumnTags(ctx context.Context, catalogIDs []uuid.UUID) (map[string]map[string]map[string]map[string][]string, error)
	// ListCatalogColumns returns every column of the given catalogs with its
	// tags and type, keyed by catalog id, to expand masks by tag (ADR 0033).
	ListCatalogColumns(ctx context.Context, catalogIDs []uuid.UUID) (map[string]CatalogColumns, error)
}

// ObjectStore keeps the signed bundles; *storage.S3Client implements it.
type ObjectStore interface {
	Put(ctx context.Context, key string, data []byte, contentType string) error
	GetReader(ctx context.Context, key string) (io.ReadCloser, string, error)
}

// ViewInspection is what the catalogs bound to enforcing engines hold in
// views: every view Baleia could read, and the engine catalog names of the
// catalogs that can hold Trino views but whose views Baleia cannot read.
type ViewInspection struct {
	Views         []CatalogView
	Uninspectable []string
}

// Publish problem codes beyond PublishProblems'.
const (
	ProblemNameConflict     = "catalog_name_conflict"
	ProblemTrustedDefiner   = "trusted_definer_view"
	ProblemViewsUninspected = "views_not_inspectable"
	ProblemWarehouseShared  = "warehouse_shared"
	// ProblemRegoInvalid refuses publishing a catalog whose hosted Rego is not
	// valid (ADR 0034): the checks did not pass, so it cannot be published.
	ProblemRegoInvalid = "rego_invalid"
	// ProblemRegoEngineOlder refuses publishing hosted Rego while an enforcing
	// engine cannot read a format_version 2 bundle (ADR 0034): it would deny
	// every user on every catalog.
	ProblemRegoEngineOlder = "rego_engine_older"
)

const (
	bundleContentType  = "application/gzip"
	bundleObjectPrefix = "data-policies/bundles/"
	// maxPublishAttempts bounds the retries of a publish that lost the race
	// for the pointer to another one.
	maxPublishAttempts = 3
	// reissueBeforeLeaseEndPct re-issues the published revision once less
	// than this share of its lease is left.
	reissueBeforeLeaseEndPct = 50
)

// RefusedError is a publish Baleia refuses, with every reason.
type RefusedError struct{ Problems []Problem }

func (e *RefusedError) Error() string {
	return fmt.Sprintf("data policy publish refused: %d problem(s)", len(e.Problems))
}

// BundleKey is the object storage key of a revision's signed bundle.
func BundleKey(revision uuid.UUID) string { return bundleObjectPrefix + revision.String() + ".tar.gz" }

// Publisher builds, signs, stores and publishes revisions (ADR 0028). Each
// revision is built once: its bundle is written to object storage under the
// revision's id before the pointer moves to it, and never rewritten.
type Publisher struct {
	Store        PublishStore
	Objects      ObjectStore
	Key          *rsa.PrivateKey
	Lease        time.Duration
	IdentityMode string
	// Trusted are the trusted Trino identities (admin and service users).
	Trusted map[string]bool
	// EngineRefusal, when set, refuses a publish that would carry hosted Rego
	// to an enforcing engine that cannot read it (ADR 0034). It judges the
	// content the publish commits, so it runs on every retry and on rollbacks.
	EngineRefusal func(ctx context.Context, content Content) ([]Problem, error)
	// Views reads the catalogs' views for the SECURITY DEFINER check (ADR
	// 0028). A re-issue that changes the masks by tag judges them because the
	// set of policied tables changed; publish and rollback receive the views
	// explicitly instead.
	Views func(ctx context.Context) (ViewInspection, error)
	Now   func() time.Time
}

func (p *Publisher) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

// PublishCatalog publishes a catalog's current policies under names, the
// catalog's names on the engines that enforce data policies, keeping every
// other catalog as the published revision has it. A catalog without enabled
// policies leaves the bundle. It refuses invalid or unchecked policies, two
// masks with one priority on a column, an engine catalog name another
// catalog already has, catalogs whose views cannot be read, and trusted-owned
// DEFINER views over a policied table.
//
// The catalog's policies are read again at every attempt: a retry after a
// concurrent publish never writes a snapshot older than what that publish
// saw.
func (p *Publisher) PublishCatalog(ctx context.Context, catalogID uuid.UUID, names []string, views ViewInspection, by uuid.UUID) (Revision, error) {
	return p.PublishCatalogReviewed(ctx, catalogID, names, views, by, "")
}

// ErrReviewStale refuses a publish or rollback whose changes are not the ones
// the caller reviewed: a draft or the published revision changed since.
var ErrReviewStale = errors.New("datapolicy: the changes are not the ones that were reviewed")

// CatalogAfter is what publishing a catalog's policies under names would make
// of it: its enabled, valid policies expanded for the catalog's columns, or no
// content when it has none.
func CatalogAfter(names []string, policies []Policy, columns CatalogColumns) (CatalogContent, bool) {
	catalog := CatalogContentOf(names, policies, columns)
	return catalog, catalog.HasPolicies()
}

// hasTagMasks reports whether any policy of the set is a mask by tag.
func hasTagMasks(policies []Policy) bool {
	for _, p := range policies {
		if p.Kind == KindTagMask {
			return true
		}
	}
	return false
}

// catalogColumns reads a catalog's columns and their tags, needed to expand a
// mask by tag (ADR 0033).
func (p *Publisher) catalogColumns(ctx context.Context, catalogID uuid.UUID) (CatalogColumns, error) {
	all, err := p.Store.ListCatalogColumns(ctx, []uuid.UUID{catalogID})
	if err != nil {
		return nil, fmt.Errorf("list the catalog's columns: %w", err)
	}
	return all[catalogID.String()], nil
}

// CatalogReview names the change of publishing a catalog from what the
// published revision holds (from) to after.
func CatalogReview(catalogID uuid.UUID, from CatalogContent, to CatalogContent) string {
	key := catalogID.String()
	return ReviewToken(map[string]CatalogContent{key: from}, map[string]CatalogContent{key: to})
}

// PublishCatalogReviewed is PublishCatalog for changes a person reviewed:
// review is CatalogReview of the change they read, and the publish fails with
// ErrReviewStale when the change it would make is another one. An empty review
// publishes whatever is current.
func (p *Publisher) PublishCatalogReviewed(ctx context.Context, catalogID uuid.UUID, names []string, views ViewInspection, by uuid.UUID, review string) (Revision, error) {
	var from CatalogContent
	// Only the published catalog's masks by tag are refreshed: other catalogs
	// keep what the published revision holds, so this publish stores nothing
	// unreviewed for them and their views cannot block it.
	scope := map[string]bool{catalogID.String(): true}
	return p.publish(ctx, ReasonPublish, nil, &by, views, scope, func(ctx context.Context, content *Content) error {
		// The review is judged against the published content this attempt
		// starts from, so a retry after a concurrent publish checks it again.
		from = content.Catalogs[catalogID.String()]
		catalog, has, err := p.catalogAfter(ctx, catalogID, names)
		if err != nil {
			return err
		}
		if !has {
			delete(content.Catalogs, catalogID.String())
			return nil
		}
		content.Catalogs[catalogID.String()] = catalog
		return nil
	}, func(_ context.Context, content Content) error {
		// The review is compared with the final expansion (after the masks by
		// tag are refreshed from the columns), so a metadata sync between the
		// two reads makes the review stale instead of storing an unreviewed
		// expansion.
		if review != "" && review != CatalogReview(catalogID, from, content.Catalogs[catalogID.String()]) {
			return ErrReviewStale
		}
		return nil
	})
}

// catalogAfter is what publishing a catalog now would make of it: its hosted
// Rego when it has a valid draft (ADR 0034; the form is replaced), else its
// enabled form policies. A catalog uses one or the other, never both.
func (p *Publisher) catalogAfter(ctx context.Context, catalogID uuid.UUID, names []string) (CatalogContent, bool, error) {
	draft, regoErr := p.Store.GetRego(ctx, catalogID)
	switch {
	case regoErr == nil:
		if draft.Validation == ValidationValid {
			return CatalogContent{
				Names: normalNames(names),
				Rego:  &CatalogRego{Package: draft.Package, Policy: draft.Policy, Tests: draft.Tests, Allow: draft.RegoAllow},
			}, true, nil
		}
	case !errors.Is(regoErr, ErrNotFound):
		return CatalogContent{}, false, fmt.Errorf("read the catalog's Rego: %w", regoErr)
	}
	// A draft that is not valid does not replace form policies: it is ignored
	// while the catalog still has form policies, and refused when it has none.
	policies, err := p.Store.ListByCatalog(ctx, catalogID)
	if err != nil {
		return CatalogContent{}, false, fmt.Errorf("list the catalog's policies: %w", err)
	}
	if problems := PublishProblems(policies); len(problems) > 0 {
		return CatalogContent{}, false, &RefusedError{Problems: problems}
	}
	var columns CatalogColumns
	if hasTagMasks(policies) {
		var err error
		if columns, err = p.catalogColumns(ctx, catalogID); err != nil {
			return CatalogContent{}, false, err
		}
	}
	catalog, has := CatalogAfter(names, policies, columns)
	if !has && regoErr == nil {
		detail := "the Rego is not valid"
		if len(draft.Errors) > 0 {
			detail = draft.Errors[0].Message
		}
		return CatalogContent{}, false, &RefusedError{Problems: []Problem{{Code: ProblemRegoInvalid, Detail: detail}}}
	}
	return catalog, has, nil
}

// CatalogAfter is what publishing the catalog now would make of it, for the
// changes and review the publish asks a person to confirm.
func (p *Publisher) CatalogAfter(ctx context.Context, catalogID uuid.UUID, names []string) (CatalogContent, bool, error) {
	return p.catalogAfter(ctx, catalogID, names)
}

// CatalogNames returns a catalog's names on the engines that serve it now,
// for a rollback. It fails when the catalog cannot carry policies today (a
// binding on an engine that does not enforce them); a nil slice and no error
// mean the catalog is gone and its policies leave the bundle.
type CatalogNames func(ctx context.Context, catalogID uuid.UUID) ([]string, error)

// Rollback publishes an earlier revision's policies again, with today's
// subjects and a fresh lease. The earlier revision stays as it is. Each
// restored catalog takes the names names returns for it now, and the
// rollback fails with names' error when a catalog cannot carry policies
// today: a binding added since then may be on an engine that would not
// enforce them.
func (p *Publisher) Rollback(ctx context.Context, revisionID uuid.UUID, views ViewInspection, by uuid.UUID, names CatalogNames) (Revision, error) {
	return p.RollbackReviewed(ctx, revisionID, views, by, names, "")
}

// restored is what a rollback to source makes of the catalogs: the revision's
// policies, each catalog under the names it has today.
func restored(ctx context.Context, source Revision, names CatalogNames) (map[string]CatalogContent, error) {
	var earlier Content
	if err := json.Unmarshal(source.Content, &earlier); err != nil {
		return nil, fmt.Errorf("read revision %s: %w", source.ID, err)
	}
	out := make(map[string]CatalogContent, len(earlier.Catalogs))
	for _, key := range slices.Sorted(maps.Keys(earlier.Catalogs)) {
		catalogID, err := uuid.Parse(key)
		if err != nil {
			return nil, fmt.Errorf("read revision %s: catalog %q: %w", source.ID, key, err)
		}
		current, err := names(ctx, catalogID)
		if err != nil {
			return nil, err
		}
		if current == nil {
			continue
		}
		catalog := earlier.Catalogs[key]
		catalog.Names = normalNames(current)
		out[key] = catalog
	}
	return out, nil
}

// RollbackPreview is what rolling back to a revision would change: the
// catalogs as published now, as the rollback would leave them, and the review
// that names the change.
func (p *Publisher) RollbackPreview(ctx context.Context, revisionID uuid.UUID, names CatalogNames) (from, to map[string]CatalogContent, review string, err error) {
	source, err := p.Store.GetRevision(ctx, revisionID)
	if err != nil {
		return nil, nil, "", err
	}
	current, _, err := p.published(ctx)
	if err != nil {
		return nil, nil, "", err
	}
	to, err = restored(ctx, source, names)
	if err != nil {
		return nil, nil, "", err
	}
	if to, err = p.expandTagMasksIn(ctx, to); err != nil {
		return nil, nil, "", err
	}
	return current.Catalogs, to, ReviewToken(current.Catalogs, to), nil
}

// expandTagMasksIn returns catalogs with their masks by tag expanded again for
// today's columns (ADR 0033), as a rollback would publish them.
func (p *Publisher) expandTagMasksIn(ctx context.Context, catalogs map[string]CatalogContent) (map[string]CatalogContent, error) {
	content := Content{Catalogs: maps.Clone(catalogs)}
	if _, err := p.refreshTagMasks(ctx, &content, nil); err != nil {
		return nil, err
	}
	return content.Catalogs, nil
}

// RollbackReviewed is Rollback for changes a person reviewed: review is the
// RollbackPreview review they read, and the rollback fails with ErrReviewStale
// when the change it would make is another one. An empty review rolls back
// whatever is current.
func (p *Publisher) RollbackReviewed(ctx context.Context, revisionID uuid.UUID, views ViewInspection, by uuid.UUID, names CatalogNames, review string) (Revision, error) {
	source, err := p.Store.GetRevision(ctx, revisionID)
	if err != nil {
		return Revision{}, err
	}
	// The names are resolved on every attempt: a retry after a concurrent
	// publish also sees a binding renamed in between.
	var from map[string]CatalogContent
	return p.publish(ctx, ReasonRollback, &source.ID, &by, views, nil, func(ctx context.Context, content *Content) error {
		from = content.Catalogs
		to, err := restored(ctx, source, names)
		if err != nil {
			return err
		}
		content.Catalogs = to
		return nil
	}, func(_ context.Context, content Content) error {
		// The review is compared with the final expansion of the restored
		// catalog's masks by tag, as a preview would show them.
		if review != "" && review != ReviewToken(from, content.Catalogs) {
			return ErrReviewStale
		}
		return nil
	})
}

// PublishInitial publishes a revision without policies when nothing is
// published yet, and reports whether it did. OPA then has a bundle to
// activate, so the engines it gates become ready: an engine cannot take the
// catalog DDL that the first policy needs before that (ADR 0028). Nobody is
// filtered until the first policy is published, as before data policies were
// turned on. Once any revision is published it does nothing, and a replica
// that loses the race to another one reports false.
func (p *Publisher) PublishInitial(ctx context.Context) (Revision, bool, error) {
	_, err := p.Store.PublishedRevision(ctx)
	if err == nil {
		return Revision{}, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Revision{}, false, err
	}
	subjects, err := p.subjects(ctx)
	if err != nil {
		return Revision{}, false, err
	}
	content := Content{Catalogs: map[string]CatalogContent{}, Subjects: subjects}
	rev, err := p.store(ctx, ReasonPublish, nil, nil, content, uuid.Nil)
	if errors.Is(err, ErrVersionConflict) {
		return Revision{}, false, nil
	}
	if err != nil {
		return Revision{}, false, err
	}
	return rev, true, nil
}

// Reissue keeps the published policies current: it publishes them again when
// the subjects changed (team membership, sign-in groups), when the columns or
// their tags changed, so a Rego catalog's data.tags or a catalog's masks by tag
// are published again (ADR 0033), or when less than half of the lease is left.
// While nothing is published it publishes the initial revision (PublishInitial).
// A re-issue that expands a mask by tag onto a new table judges the views over
// that table; when one refuses the coverage, the previous expansion stays and
// the subjects and lease are still published, with the refusal returned beside
// the new revision. Any other re-issue does not judge the views, so a lease
// refresh is never refused for something that did not change.
func (p *Publisher) Reissue(ctx context.Context) (Revision, bool, error) {
	published, err := p.Store.PublishedRevision(ctx)
	if errors.Is(err, ErrNotFound) {
		return p.PublishInitial(ctx)
	}
	if err != nil {
		return Revision{}, false, err
	}
	var content Content
	if err := json.Unmarshal(published.Content, &content); err != nil {
		return Revision{}, false, fmt.Errorf("read revision %s: %w", published.ID, err)
	}
	subjects, err := p.subjects(ctx)
	if err != nil {
		return Revision{}, false, err
	}
	subjectsChanged := !subjectsEqual(content.Subjects, subjects)
	oldTags := content.Tags
	if err := p.applyTags(ctx, &content); err != nil {
		return Revision{}, false, err
	}
	beforePolicied := content.PoliciedTables()
	beforeCatalogs := maps.Clone(content.Catalogs)
	masksChanged, err := p.refreshTagMasks(ctx, &content, nil)
	if err != nil {
		return Revision{}, false, err
	}
	// Only a re-issue that puts a new table under policy judges the views; one
	// that removes masks (or only moves them between policied tables) must not
	// let an unrelated trusted view block the lease renewal. When a view refuses
	// the new coverage, only the tables it blocks keep their previous expansion
	// (an uninspectable or unreadable check keeps all of them), and the subjects
	// and lease are still published, so a view problem never blocks a revocation
	// or lets the lease lapse; the refusal is reported after the safe revision
	// is stored.
	var refusal error
	if masksChanged {
		if added := policiedAdded(beforePolicied, content.PoliciedTables()); len(added) > 0 {
			problems, blocked, viewErr := p.reissueViewProblems(ctx, added)
			switch {
			case viewErr != nil:
				revertAddedTables(&content, beforeCatalogs, added)
				masksChanged = !catalogsTablesEqual(beforeCatalogs, content.Catalogs)
				refusal = viewErr
			case len(problems) > 0:
				revertAddedTables(&content, beforeCatalogs, blocked)
				masksChanged = !catalogsTablesEqual(beforeCatalogs, content.Catalogs)
				refusal = &RefusedError{Problems: problems}
			}
		}
	}
	reason := ReasonSubjects
	switch {
	case subjectsChanged:
		// ReasonSubjects
	case !tagsEqual(oldTags, content.Tags) || masksChanged:
		reason = ReasonTags
	default:
		left := published.NotAfter.Sub(p.now())
		if left > p.Lease*reissueBeforeLeaseEndPct/100 {
			if refusal != nil {
				return published, false, refusal
			}
			return published, false, nil
		}
		reason = ReasonReissue
	}
	content.Subjects = subjects
	rev, err := p.store(ctx, reason, &published.ID, nil, content, published.ID)
	if err != nil {
		return Revision{}, false, err
	}
	return rev, true, refusal
}

// reissueViewProblems judges only the views over tables the new expansion puts
// under policy, so a view over a table already policied cannot block a re-issue.
// It returns the problems and the tables they block (the tables a trusted view
// reads, or every added table of a catalog whose views cannot be inspected).
func (p *Publisher) reissueViewProblems(ctx context.Context, added map[TableName]bool) ([]Problem, map[TableName]bool, error) {
	if p.Views == nil {
		return nil, nil, errors.New("datapolicy: re-issue cannot judge views: no view inspector")
	}
	views, err := p.Views(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("re-issue: read the views: %w", err)
	}
	var problems []Problem
	blocked := map[TableName]bool{}
	uninspectable := slices.Clone(views.Uninspectable)
	slices.Sort(uninspectable)
	for _, name := range slices.Compact(uninspectable) {
		lower := strings.ToLower(name)
		hit := false
		for t := range added {
			if t.Catalog == lower {
				blocked[t] = true
				hit = true
			}
		}
		if hit {
			problems = append(problems, Problem{Code: ProblemViewsUninspected, Detail: name})
		}
	}
	for _, v := range TrustedDefinerViews(DefinerReach(views.Views, added), p.Trusted) {
		problems = append(problems, Problem{Code: ProblemTrustedDefiner, Detail: v.View.String()})
		for _, t := range v.Reads {
			if added[t] {
				blocked[t] = true
			}
		}
	}
	return problems, blocked, nil
}

// publish applies change to the published content, refreshes the subjects and
// the masks by tag, verifies the result and publishes it. verify, when set,
// runs after the final refresh so it judges the content that is stored. A
// concurrent publish that landed first makes it start over from the new
// revision.
func (p *Publisher) publish(ctx context.Context, reason RevisionReason, source, by *uuid.UUID, views ViewInspection, tagMaskScope map[string]bool, change func(context.Context, *Content) error, verify func(context.Context, Content) error) (Revision, error) {
	for attempt := 1; ; attempt++ {
		content, base, err := p.published(ctx)
		if err != nil {
			return Revision{}, err
		}
		if err := change(ctx, &content); err != nil {
			return Revision{}, err
		}
		if content.Subjects, err = p.subjects(ctx); err != nil {
			return Revision{}, err
		}
		if err := p.applyTags(ctx, &content); err != nil {
			return Revision{}, err
		}
		if _, err := p.refreshTagMasks(ctx, &content, tagMaskScope); err != nil {
			return Revision{}, err
		}
		if verify != nil {
			if err := verify(ctx, content); err != nil {
				return Revision{}, err
			}
		}
		problems := p.contentProblems(content, views)
		if p.EngineRefusal != nil {
			engineProblems, err := p.EngineRefusal(ctx, content)
			if err != nil {
				return Revision{}, err
			}
			problems = append(problems, engineProblems...)
		}
		if len(problems) > 0 {
			return Revision{}, &RefusedError{Problems: problems}
		}
		rev, err := p.store(ctx, reason, source, by, content, base)
		if errors.Is(err, ErrVersionConflict) && attempt < maxPublishAttempts {
			continue
		}
		return rev, err
	}
}

// published returns the published content and its revision id, or an empty
// content and uuid.Nil when nothing is published.
func (p *Publisher) published(ctx context.Context) (Content, uuid.UUID, error) {
	rev, err := p.Store.PublishedRevision(ctx)
	if errors.Is(err, ErrNotFound) {
		return Content{Catalogs: map[string]CatalogContent{}}, uuid.Nil, nil
	}
	if err != nil {
		return Content{}, uuid.Nil, err
	}
	var content Content
	if err := json.Unmarshal(rev.Content, &content); err != nil {
		return Content{}, uuid.Nil, fmt.Errorf("read revision %s: %w", rev.ID, err)
	}
	if content.Catalogs == nil {
		content.Catalogs = map[string]CatalogContent{}
	}
	return content, rev.ID, nil
}

func (p *Publisher) subjects(ctx context.Context) (map[string]SubjectEntry, error) {
	sources, err := p.Store.ListSubjectSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("build the subject map: %w", err)
	}
	return Subjects(p.IdentityMode, sources), nil
}

// applyTags sets content.Tags from the current column tags, for the catalogs
// that carry hosted Rego (ADR 0033): only their Rego reads data.tags, keyed by
// the catalog's engine names. A revision without Rego carries no tags.
func (p *Publisher) applyTags(ctx context.Context, content *Content) error {
	var regoIDs []uuid.UUID
	for catalogID, catalog := range content.Catalogs {
		if catalog.Rego == nil {
			continue
		}
		id, err := uuid.Parse(catalogID)
		if err != nil {
			return fmt.Errorf("read the column tags: catalog %q: %w", catalogID, err)
		}
		regoIDs = append(regoIDs, id)
	}
	if len(regoIDs) == 0 {
		content.Tags = nil
		return nil
	}
	tags, err := p.Store.ListColumnTags(ctx, regoIDs)
	if err != nil {
		return fmt.Errorf("read the column tags: %w", err)
	}
	content.Tags = nil
	for catalogID, catalog := range content.Catalogs {
		if catalog.Rego == nil {
			continue
		}
		byCatalog, ok := tags[catalogID]
		if !ok {
			continue
		}
		for _, name := range catalog.Names {
			if content.Tags == nil {
				content.Tags = map[string]map[string]map[string]map[string][]string{}
			}
			content.Tags[name] = byCatalog
		}
	}
	return nil
}

// refreshTagMasks re-expands the masks by tag of the form catalogs in content
// with the current columns and their tags (ADR 0033), and reports whether any
// column's masks changed. only limits the refresh to those catalog keys; nil
// refreshes every catalog that has masks by tag. The bundle carries only the
// expanded column masks, so a column added or tagged changes the content and
// builds a new revision.
func (p *Publisher) refreshTagMasks(ctx context.Context, content *Content, only map[string]bool) (bool, error) {
	var ids []uuid.UUID
	inScope := func(key string, catalog CatalogContent) bool {
		if len(catalog.TagMasks) == 0 {
			return false
		}
		return only == nil || only[key]
	}
	for key, catalog := range content.Catalogs {
		if !inScope(key, catalog) {
			continue
		}
		id, err := uuid.Parse(key)
		if err != nil {
			return false, fmt.Errorf("read the column tags: catalog %q: %w", key, err)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return false, nil
	}
	columns, err := p.Store.ListCatalogColumns(ctx, ids)
	if err != nil {
		return false, fmt.Errorf("read the catalog columns: %w", err)
	}
	changed := false
	for key, catalog := range content.Catalogs {
		if !inScope(key, catalog) {
			continue
		}
		expanded := ExpandTagMasks(catalog, columns[key])
		if !tablesEqual(catalog.Tables, expanded.Tables) {
			changed = true
		}
		content.Catalogs[key] = expanded
	}
	return changed, nil
}

// contentProblems are the reasons content cannot be published as a whole.
func (p *Publisher) contentProblems(content Content, views ViewInspection) []Problem {
	var problems []Problem
	for _, name := range content.NameConflicts() {
		problems = append(problems, Problem{Code: ProblemNameConflict, Detail: name})
	}
	policied := content.PoliciedTables()
	if len(policied) == 0 {
		return problems
	}
	for _, name := range slices.Sorted(slices.Values(views.Uninspectable)) {
		problems = append(problems, Problem{Code: ProblemViewsUninspected, Detail: name})
	}
	for _, v := range TrustedDefinerViews(DefinerReach(views.Views, policied), p.Trusted) {
		problems = append(problems, Problem{Code: ProblemTrustedDefiner, Detail: v.View.String()})
	}
	return problems
}

// store builds the revision of content, writes its signed bundle and then
// publishes it over base.
func (p *Publisher) store(ctx context.Context, reason RevisionReason, source, by *uuid.UUID, content Content, base uuid.UUID) (Revision, error) {
	if content.Catalogs == nil {
		content.Catalogs = map[string]CatalogContent{}
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return Revision{}, fmt.Errorf("encode the revision: %w", err)
	}
	rev := NewRevision(reason, raw, p.now().Add(p.Lease), by)
	rev.SourceID = source
	tarball, err := Bundle(rev, content, p.Key)
	if err != nil {
		return Revision{}, err
	}
	// The object exists before any pointer can name it; a publish that then
	// fails leaves an unreferenced object, never a dangling pointer.
	if err := p.Objects.Put(ctx, BundleKey(rev.ID), tarball, bundleContentType); err != nil {
		return Revision{}, fmt.Errorf("store the bundle: %w", err)
	}
	return p.Store.PublishRevision(ctx, rev, base)
}

// CatalogChanged reports whether a catalog's current policies differ from
// what the published revision holds for it: the catalog has a draft.
func (p *Publisher) CatalogChanged(ctx context.Context, catalogID uuid.UUID, names []string) (bool, error) {
	content, _, err := p.published(ctx)
	if err != nil {
		return false, err
	}
	published, ok := content.Catalogs[catalogID.String()]
	draft, regoErr := p.Store.GetRego(ctx, catalogID)
	if regoErr == nil && draft.Validation == ValidationValid {
		if !ok || published.Rego == nil {
			return true, nil
		}
		current := &CatalogRego{Package: draft.Package, Policy: draft.Policy, Tests: draft.Tests, Allow: draft.RegoAllow}
		a, err := json.Marshal(current)
		if err != nil {
			return false, err
		}
		b, err := json.Marshal(published.Rego)
		if err != nil {
			return false, err
		}
		if !bytes.Equal(a, b) {
			return true, nil
		}
		return !slices.Equal(normalNames(names), normalNames(published.Names)), nil
	}
	// A pending or invalid draft does not hide a change to the form policies or
	// to the published Rego: the comparison continues below.
	if regoErr != nil && !errors.Is(regoErr, ErrNotFound) {
		return false, regoErr
	}
	if ok && published.Rego != nil {
		return true, nil
	}
	policies, err := p.Store.ListByCatalog(ctx, catalogID)
	if err != nil {
		return false, err
	}
	var columns CatalogColumns
	if hasTagMasks(policies) {
		if columns, err = p.catalogColumns(ctx, catalogID); err != nil {
			return false, err
		}
	}
	current := CatalogContentOf(names, policies, columns)
	if !ok {
		return current.HasPolicies(), nil
	}
	if current.HasPolicies() && !slices.Equal(normalNames(current.Names), normalNames(published.Names)) {
		return true, nil
	}
	if !tablesEqual(current.Tables, published.Tables) {
		return true, nil
	}
	if len(current.TagMasks) == 0 && len(published.TagMasks) == 0 {
		return false, nil
	}
	a, err := json.Marshal(current.TagMasks)
	if err != nil {
		return false, err
	}
	b, err := json.Marshal(published.TagMasks)
	if err != nil {
		return false, err
	}
	return !bytes.Equal(a, b), nil
}

// policiedAdded lists the tables after puts under policy that before did not:
// only that new coverage can introduce a view bypass.
func policiedAdded(before, after map[TableName]bool) map[TableName]bool {
	var added map[TableName]bool
	for t := range after {
		if !before[t] {
			if added == nil {
				added = map[TableName]bool{}
			}
			added[t] = true
		}
	}
	return added
}

// revertAddedTables restores the previous state of the tables in added within
// content, leaving the new masks on already-policied tables and in other
// catalogs in place.
func revertAddedTables(content *Content, before map[string]CatalogContent, added map[TableName]bool) {
	nameToKey := map[string]string{}
	for key, catalog := range content.Catalogs {
		for _, name := range catalog.Names {
			nameToKey[strings.ToLower(name)] = key
		}
	}
	for t := range added {
		key, ok := nameToKey[strings.ToLower(t.Catalog)]
		if !ok {
			continue
		}
		catalog := content.Catalogs[key]
		old, hadKey := before[key]
		var oldTable *TablePolicies
		var hadOld bool
		if hadKey {
			oldTable, hadOld = old.Tables[t.Schema][t.Table]
		}
		if hadOld {
			if catalog.Tables == nil {
				catalog.Tables = map[string]map[string]*TablePolicies{}
			}
			if catalog.Tables[t.Schema] == nil {
				catalog.Tables[t.Schema] = map[string]*TablePolicies{}
			}
			catalog.Tables[t.Schema][t.Table] = oldTable
		} else if catalog.Tables[t.Schema] != nil {
			delete(catalog.Tables[t.Schema], t.Table)
			if len(catalog.Tables[t.Schema]) == 0 {
				delete(catalog.Tables, t.Schema)
			}
		}
		content.Catalogs[key] = catalog
	}
}

// catalogsTablesEqual reports whether every catalog carries the same tables.
func catalogsTablesEqual(a, b map[string]CatalogContent) bool {
	if len(a) != len(b) {
		return false
	}
	for key, ca := range a {
		cb, ok := b[key]
		if !ok || !tablesEqual(ca.Tables, cb.Tables) {
			return false
		}
	}
	return true
}

// tablesEqual reports whether two table maps agree, treating a missing map and
// an empty one as the same.
func tablesEqual(a, b map[string]map[string]*TablePolicies) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	av, errA := json.Marshal(a)
	bv, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(av, bv)
}

// normalNames sorts names and drops repeats.
func normalNames(names []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(names)))
}

func subjectsEqual(a, b map[string]SubjectEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for _, k := range slices.Sorted(maps.Keys(a)) {
		x, y := a[k], b[k]
		if x.User != y.User || x.ServiceAccount != y.ServiceAccount || !slices.Equal(x.Teams, y.Teams) || !slices.Equal(x.Groups, y.Groups) {
			return false
		}
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

// tagsEqual reports whether two tag maps carry the same tags.
func tagsEqual(a, b map[string]map[string]map[string]map[string][]string) bool {
	av, errA := json.Marshal(a)
	bv, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(av, bv)
}
