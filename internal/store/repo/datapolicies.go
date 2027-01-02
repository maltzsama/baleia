package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DataPolicies persists data policies and their immutable revisions (ADR
// 0028, #1143). Revisions have no update or delete here: a revision is built
// once and never rewritten.
type DataPolicies struct {
	db *gorm.DB
	// external reports whether an external OPA governs
	// (BALEIA_DATA_POLICIES=external). Nil means no.
	external func() bool
}

// NewDataPolicies builds the data policy store.
func NewDataPolicies(db *gorm.DB) *DataPolicies { return &DataPolicies{db: db} }

// SetDataPoliciesExternal wires whether an external OPA governs
// (BALEIA_DATA_POLICIES=external). Call it once, at startup.
func (r *DataPolicies) SetDataPoliciesExternal(external func() bool) { r.external = external }

// Create stores a new policy at version 1. A second policy with the same name
// on the same table, or a mask by tag and a column mask of the catalog sharing
// a name, fails with datapolicy.ErrNameTaken. The check and the insert hold
// the catalog's row lock, so two concurrent writes cannot both pass the
// cross-kind check (ADR 0033).
func (r *DataPolicies) Create(ctx context.Context, p datapolicy.Policy) (datapolicy.Policy, error) {
	now := time.Now().UTC()
	if p.ID == uuid.Nil {
		p.ID = uuid.New()
	}
	p.Version, p.CreatedAt, p.UpdatedAt = 1, now, now
	row, err := toDataPolicyRow(p)
	if err != nil {
		return datapolicy.Policy{}, err
	}
	var out datapolicy.Policy
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDataPolicyCatalog(tx, p.Target.CatalogID); err != nil {
			return err
		}
		if err := checkCrossKindName(tx, p, uuid.Nil); err != nil {
			return err
		}
		if err := tx.Create(&row).Error; err != nil {
			return dataPolicyWriteError(err)
		}
		var decodeErr error
		out, decodeErr = fromDataPolicyRow(row)
		return decodeErr
	})
	if err != nil {
		return datapolicy.Policy{}, err
	}
	return out, nil
}

// lockDataPolicyCatalog takes the catalog's row lock for the duration of the
// transaction, serializing the policy name checks and writes of one catalog.
func lockDataPolicyCatalog(tx *gorm.DB, catalogID uuid.UUID) error {
	var ids []string
	return tx.Model(&model.Catalog{}).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("id = ?", catalogID.String()).Pluck("id", &ids).Error
}

// checkCrossKindName refuses a mask by tag and a column mask of the catalog
// with the same name: the expanded masks of a tag mask carry its name, so the
// two cannot be told apart (ADR 0033). exclude is the policy being updated.
func checkCrossKindName(tx *gorm.DB, p datapolicy.Policy, exclude uuid.UUID) error {
	if p.Kind != datapolicy.KindTagMask && p.Kind != datapolicy.KindColumnMask {
		return nil
	}
	other := datapolicy.KindColumnMask
	if p.Kind == datapolicy.KindColumnMask {
		other = datapolicy.KindTagMask
	}
	q := tx.Model(&model.DataPolicy{}).
		Where("catalog_id = ? AND name = ? AND kind = ?", p.Target.CatalogID.String(), p.Name, string(other))
	if exclude != uuid.Nil {
		q = q.Where("id <> ?", exclude.String())
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return datapolicy.ErrNameTaken
	}
	return nil
}

// Get returns one policy, or datapolicy.ErrNotFound.
func (r *DataPolicies) Get(ctx context.Context, id uuid.UUID) (datapolicy.Policy, error) {
	var row model.DataPolicy
	err := r.db.WithContext(ctx).Where("id = ?", id.String()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return datapolicy.Policy{}, datapolicy.ErrNotFound
	}
	if err != nil {
		return datapolicy.Policy{}, err
	}
	return fromDataPolicyRow(row)
}

// ListByCatalog returns the policies of one catalog, by table and name.
func (r *DataPolicies) ListByCatalog(ctx context.Context, catalogID uuid.UUID) ([]datapolicy.Policy, error) {
	var rows []model.DataPolicy
	err := r.db.WithContext(ctx).Where("catalog_id = ?", catalogID.String()).
		Order("schema_name").Order("table_name").Order("name").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]datapolicy.Policy, 0, len(rows))
	for _, row := range rows {
		p, err := fromDataPolicyRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// Update replaces a policy's authored fields and its validation, if its
// version is still expected. The target's catalog and the author do not
// change. It fails with datapolicy.ErrVersionConflict when another update
// came first, and datapolicy.ErrNotFound when the policy is gone. The name
// check of a mask by tag or a column mask holds the catalog's row lock, as
// Create does.
func (r *DataPolicies) Update(ctx context.Context, p datapolicy.Policy, expected int64) (datapolicy.Policy, error) {
	row, err := toDataPolicyRow(p)
	if err != nil {
		return datapolicy.Policy{}, err
	}
	changes := map[string]any{
		"schema_name": row.SchemaName, "table_name": row.TableNameValue, "column_name": row.ColumnName,
		"tag_name": row.TagName, "name": row.Name, "kind": row.Kind, "mode": row.Mode, "priority": row.Priority,
		"subjects": row.Subjects, "expression": row.Expression, "template": row.Template,
		"constant_value": row.ConstantValue, "keep_characters": row.KeepCharacters, "keep_from": row.KeepFrom,
		"state": row.State, "description": row.Description, "compiled": row.Compiled,
		"validation": row.Validation, "invalid_reason": row.InvalidReason, "invalid_detail": row.InvalidDetail,
		"version": expected + 1, "updated_at": time.Now().UTC(),
	}
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDataPolicyCatalog(tx, p.Target.CatalogID); err != nil {
			return err
		}
		if err := checkCrossKindName(tx, p, p.ID); err != nil {
			return err
		}
		res := tx.Model(&model.DataPolicy{}).
			Where("id = ? AND version = ?", p.ID.String(), expected).
			Updates(changes)
		if res.Error != nil {
			return dataPolicyWriteError(res.Error)
		}
		if res.RowsAffected == 0 {
			var existing model.DataPolicy
			err := tx.Where("id = ?", p.ID.String()).First(&existing).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return datapolicy.ErrNotFound
			}
			if err != nil {
				return err
			}
			return datapolicy.ErrVersionConflict
		}
		return nil
	})
	if err != nil {
		return datapolicy.Policy{}, err
	}
	return r.Get(ctx, p.ID)
}

// Delete removes a policy and reports whether it existed. Published revisions
// keep their copy.
func (r *DataPolicies) Delete(ctx context.Context, id uuid.UUID) (bool, error) {
	res := r.db.WithContext(ctx).Where("id = ?", id.String()).Delete(&model.DataPolicy{})
	return res.RowsAffected > 0, res.Error
}

// CatalogHasPolicies reports whether a catalog carries any data policy,
// enabled or not, in its draft or in the published revision: a policy
// deleted from the draft stays in force until the next publish.
func (r *DataPolicies) CatalogHasPolicies(ctx context.Context, catalogID uuid.UUID) (bool, error) {
	var n int64
	if err := r.db.WithContext(ctx).Model(&model.DataPolicy{}).
		Where("catalog_id = ?", catalogID.String()).Limit(1).Count(&n).Error; err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	published, err := r.publishedCatalogs(ctx)
	if err != nil {
		return false, err
	}
	return published[catalogID], nil
}

// EngineServesPoliciedCatalogs reports whether an engine has a binding of a
// catalog that carries data policies, in its draft or in the published
// revision.
func (r *DataPolicies) EngineServesPoliciedCatalogs(ctx context.Context, engineID uuid.UUID) (bool, error) {
	bound := r.db.Model(&model.CatalogBinding{}).Select("catalog_id").Where("engine_id = ?", engineID.String())
	var n int64
	if err := r.db.WithContext(ctx).Model(&model.DataPolicy{}).
		Where("catalog_id IN (?)", bound).Limit(1).Count(&n).Error; err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	published, err := r.publishedCatalogs(ctx)
	if err != nil || len(published) == 0 {
		return false, err
	}
	var ids []string
	if err := r.db.WithContext(ctx).Model(&model.CatalogBinding{}).
		Where("engine_id = ?", engineID.String()).Pluck("catalog_id", &ids).Error; err != nil {
		return false, err
	}
	for _, raw := range ids {
		if id, err := uuid.Parse(raw); err == nil && published[id] {
			return true, nil
		}
	}
	return false, nil
}

// publishedCatalogs returns the catalogs the published revision holds
// policies for; none when nothing is published.
func (r *DataPolicies) publishedCatalogs(ctx context.Context) (map[uuid.UUID]bool, error) {
	rev, err := r.PublishedRevision(ctx)
	if errors.Is(err, datapolicy.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var content datapolicy.Content
	if err := json.Unmarshal(rev.Content, &content); err != nil {
		return nil, fmt.Errorf("read revision %s: %w", rev.ID, err)
	}
	out := make(map[uuid.UUID]bool, len(content.Catalogs))
	for key, catalog := range content.Catalogs {
		id, err := uuid.Parse(key)
		if err != nil {
			return nil, fmt.Errorf("read revision %s: catalog %q: %w", rev.ID, key, err)
		}
		out[id] = catalog.HasPolicies()
	}
	return out, nil
}

// PoliciedWithheld reports the catalogs the published revision holds policies
// for, and every catalog when it cannot be read. Unlike PolicyWithheld it does
// not include catalogs that share a warehouse with a policied one.
func (r *DataPolicies) PoliciedWithheld(ctx context.Context) func(uuid.UUID) bool {
	published, err := r.publishedCatalogs(ctx)
	if err != nil {
		r.db.Logger.Warn(ctx, "the published data policies cannot be read; catalogs are withheld from engines that do not apply them: %v", err)
		return func(uuid.UUID) bool { return true }
	}
	return func(id uuid.UUID) bool { return published[id] }
}

// PolicyWithheld reports which catalogs must be kept out of the scope of an
// engine that applies no data policy (ADR 0032, ADR 0033). With an external OPA
// every catalog is withheld: the customer's OPA governs them all. Otherwise it
// is those the published revision holds policies for and those that share a
// warehouse with one of them, and every catalog when either cannot be read.
// Both are read once, by this call.
func (r *DataPolicies) PolicyWithheld(ctx context.Context) func(uuid.UUID) bool {
	if r.external != nil && r.external() {
		return func(uuid.UUID) bool { return true }
	}
	withheld, err := r.withheldCatalogs(ctx)
	if err != nil {
		r.db.Logger.Warn(ctx, "the published data policies cannot be read; catalogs are withheld from engines that do not apply them: %v", err)
		return func(uuid.UUID) bool { return true }
	}
	return func(id uuid.UUID) bool { return withheld[id] }
}

// withheldCatalogs are the catalogs PolicyWithheld reports.
func (r *DataPolicies) withheldCatalogs(ctx context.Context) (map[uuid.UUID]bool, error) {
	published, err := r.publishedCatalogs(ctx)
	if err != nil {
		return nil, err
	}
	shared, err := r.SharedWarehouses(ctx, published)
	if err != nil {
		return nil, err
	}
	for _, s := range shared {
		published[s.OtherID] = true
	}
	return published, nil
}

// CreateRevision stores a revision under the next number without publishing
// it.
func (r *DataPolicies) CreateRevision(ctx context.Context, rev datapolicy.Revision) (datapolicy.Revision, error) {
	var out datapolicy.Revision
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		created, err := createRevision(tx, rev)
		out = created
		return err
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return out, err
}

// PublishRevision stores a revision under the next number and moves the
// published pointer to it, in one transaction: a replica never serves a
// pointer to a revision that is not stored. The pointer must still name base,
// read under a row lock, or the call fails with datapolicy.ErrVersionConflict:
// two publishes built on the same revision cannot both land, so neither loses
// the other's change. A first publication (base uuid.Nil) inserts the pointer
// before anything else and never overwrites one: a concurrent first
// publication that wrote it first, or took the revision number first, makes it
// fail the same way.
//
// A publish or a rollback locks the connections of the catalogs it holds
// policies for, then those catalogs (lockPoliciedCatalogs), then the engines
// they are bound to, and fails with datapolicy.ErrPoliciesUnenforced when one
// does not enforce data policies (requireEnforcingEngines). Engines that
// follow a connection are left out. A catalog that gets its first published
// policies on a warehouse it shares fails with a datapolicy.RefusedError
// (requireFirstPoliciesAlone).
func (r *DataPolicies) PublishRevision(ctx context.Context, rev datapolicy.Revision, base uuid.UUID) (datapolicy.Revision, error) {
	var out datapolicy.Revision
	var policied, connections []string
	if rev.Reason == datapolicy.ReasonPublish || rev.Reason == datapolicy.ReasonRollback {
		var err error
		if policied, err = policiedCatalogs(rev.Content); err != nil {
			return out, err
		}
		// Read before the transaction, which locks these connections before
		// the catalogs; a catalog never changes connection.
		if err := r.db.WithContext(ctx).Model(&model.Catalog{}).Where("id IN ?", policied).
			Distinct().Order("connection_id").Pluck("connection_id", &connections).Error; err != nil {
			return out, err
		}
	}
	// A first publication's number is read outside the transaction too. One
	// that takes it meanwhile makes the insert fail.
	var last int64
	if base == uuid.Nil {
		var err error
		if last, err = lastRevisionNumber(r.db.WithContext(ctx)); err != nil {
			return out, err
		}
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The pointer comes before every other lock, as in a catalog write
		// (warehouse_guard.go).
		var err error
		if base == uuid.Nil {
			out, err = publishFirst(tx, rev, last+1, connections, policied)
		} else {
			out, err = publishOver(tx, rev, base, connections, policied)
		}
		return err
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return datapolicy.Revision{}, datapolicy.ErrVersionConflict
	}
	if err != nil {
		return datapolicy.Revision{}, err
	}
	return out, nil
}

// publishFirst inserts the revision and the pointer before any lock or check.
// There is no pointer to lock yet: inserting it takes its lock, which comes
// before every other, as in a catalog write. A refusal rolls both back.
func publishFirst(tx *gorm.DB, rev datapolicy.Revision, number int64, connections, policied []string) (datapolicy.Revision, error) {
	created, err := insertRevision(tx, rev, number)
	if err != nil {
		return datapolicy.Revision{}, err
	}
	pointer := model.DataPolicyPointer{ID: true, RevisionID: model.UUID(created.ID.String()), UpdatedAt: time.Now().UTC()}
	if err := tx.Create(&pointer).Error; err != nil {
		return datapolicy.Revision{}, fmt.Errorf("create the published pointer: %w", err)
	}
	if err := lockPoliciedCatalogs(tx, connections, policied); err != nil {
		return datapolicy.Revision{}, err
	}
	if err := requireFirstPoliciesAlone(tx, nil, policied); err != nil {
		return datapolicy.Revision{}, err
	}
	return created, requireEnforcingEngines(tx, policied)
}

// publishOver moves the pointer from base to a new revision.
func publishOver(tx *gorm.DB, rev datapolicy.Revision, base uuid.UUID, connections, policied []string) (datapolicy.Revision, error) {
	if err := lockPublishedPolicies(tx); err != nil {
		return datapolicy.Revision{}, err
	}
	if err := lockPoliciedCatalogs(tx, connections, policied); err != nil {
		return datapolicy.Revision{}, err
	}
	var pointers []model.DataPolicyPointer
	if err := tx.Where("id = ?", true).Find(&pointers).Error; err != nil {
		return datapolicy.Revision{}, err
	}
	if len(pointers) == 0 || string(pointers[0].RevisionID) != base.String() {
		return datapolicy.Revision{}, datapolicy.ErrVersionConflict
	}
	published, err := NewDataPolicies(tx).publishedCatalogs(tx.Statement.Context)
	if err != nil {
		return datapolicy.Revision{}, err
	}
	if err := requireFirstPoliciesAlone(tx, published, policied); err != nil {
		return datapolicy.Revision{}, err
	}
	if err := requireEnforcingEngines(tx, policied); err != nil {
		return datapolicy.Revision{}, err
	}
	created, err := createRevision(tx, rev)
	if err != nil {
		return datapolicy.Revision{}, err
	}
	if err := tx.Model(&model.DataPolicyPointer{}).Where("id = ?", true).
		Updates(map[string]any{"revision_id": model.UUID(created.ID.String()), "updated_at": time.Now().UTC()}).Error; err != nil {
		return datapolicy.Revision{}, fmt.Errorf("move the published pointer: %w", err)
	}
	return created, nil
}

// policiedCatalogs returns the ids of the catalogs content holds policies for.
func policiedCatalogs(raw []byte) ([]string, error) {
	var content datapolicy.Content
	if err := json.Unmarshal(raw, &content); err != nil {
		return nil, fmt.Errorf("datapolicy revision: %w", err)
	}
	catalogs := make([]string, 0, len(content.Catalogs))
	for key, catalog := range content.Catalogs {
		if catalog.HasPolicies() {
			catalogs = append(catalogs, key)
		}
	}
	return catalogs, nil
}

// lockPoliciedCatalogs locks the connections, then the catalogs, each in id
// order. A new binding locks its catalog before it checks the published
// revision, so a binding and the publish of its catalog's policies cannot
// interleave (ADR 0028). The connections come first because every catalog
// write takes them first, and one on a followed connection goes on to lock all
// its catalogs. It runs before the checks, so they read every binding that
// committed first. A re-issue skips it: it never adds a policy, and refusing
// it would let the lease lapse for every user.
func lockPoliciedCatalogs(tx *gorm.DB, connections, catalogs []string) error {
	if len(catalogs) == 0 {
		return nil
	}
	for _, id := range connections {
		if err := lockConnection(tx, id); err != nil {
			return err
		}
	}
	var rows []model.Catalog
	return tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("id IN ?", catalogs).Order("id").Find(&rows).Error
}

// requireEnforcingEngines locks, in id order, every engine bound to one of
// catalogs, and fails with datapolicy.ErrPoliciesUnenforced when one does not
// enforce data policies. Turning an engine's data_policies off takes the same
// row lock before it checks the published revision, so the two cannot
// interleave (ADR 0028).
//
// An engine that follows a connection is neither checked nor locked. Skipping
// it is safe because its catalog scope is read at each statement and leaves
// the published catalogs out. Not locking it also matters: a reconcile of the
// connection locks those engines before the catalogs a publish already holds.
func requireEnforcingEngines(tx *gorm.DB, catalogs []string) error {
	if len(catalogs) == 0 {
		return nil
	}
	var bound []string
	if err := tx.Model(&model.CatalogBinding{}).Where("catalog_id IN ?", catalogs).
		Pluck("engine_id", &bound).Error; err != nil {
		return err
	}
	if len(bound) == 0 {
		return nil
	}
	// The connection of an engine never changes, so this read takes no lock.
	var engineIDs []string
	if err := tx.Model(&model.Engine{}).Where("id IN ? AND catalog_connection_id IS NULL", bound).
		Order("id").Pluck("id", &engineIDs).Error; err != nil {
		return err
	}
	// One row at a time: MySQL and MariaDB may answer a list by a scan, which
	// locks the engines it was meant to leave alone.
	for _, id := range engineIDs {
		var engine model.Engine
		found := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("id = ?", id).Find(&engine)
		if found.Error != nil {
			return found.Error
		}
		// No row: the engine was deleted after its id was read.
		if found.RowsAffected > 0 && !engine.DataPolicies {
			return datapolicy.ErrPoliciesUnenforced
		}
	}
	return nil
}

// PublishedRevision returns the revision the pointer names, or
// datapolicy.ErrNotFound when nothing was ever published.
func (r *DataPolicies) PublishedRevision(ctx context.Context) (datapolicy.Revision, error) {
	var pointer model.DataPolicyPointer
	err := r.db.WithContext(ctx).Where("id = ?", true).First(&pointer).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return datapolicy.Revision{}, datapolicy.ErrNotFound
	}
	if err != nil {
		return datapolicy.Revision{}, err
	}
	id, err := uuid.Parse(string(pointer.RevisionID))
	if err != nil {
		return datapolicy.Revision{}, fmt.Errorf("published pointer: %w", err)
	}
	return r.GetRevision(ctx, id)
}

// createRevision takes the next number in tx and stores rev under it. A
// concurrent writer that took the number first makes this one fail on the
// unique number rather than share it.
func createRevision(tx *gorm.DB, rev datapolicy.Revision) (datapolicy.Revision, error) {
	last, err := lastRevisionNumber(tx)
	if err != nil {
		return datapolicy.Revision{}, err
	}
	return insertRevision(tx, rev, last+1)
}

// lastRevisionNumber is the highest number taken, 0 when there is none.
func lastRevisionNumber(tx *gorm.DB) (int64, error) {
	var last []int64
	if err := tx.Model(&model.DataPolicyRevision{}).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "number"}, Desc: true}).
		Limit(1).Pluck("number", &last).Error; err != nil || len(last) == 0 {
		return 0, err
	}
	return last[0], nil
}

// insertRevision stores rev under number.
func insertRevision(tx *gorm.DB, rev datapolicy.Revision, number int64) (datapolicy.Revision, error) {
	if !json.Valid(rev.Content) {
		return datapolicy.Revision{}, errors.New("datapolicy revision: content is not JSON")
	}
	rev.Number = number
	rev.CreatedAt = time.Now().UTC()
	row := toRevisionRow(rev)
	if err := tx.Create(&row).Error; err != nil {
		return datapolicy.Revision{}, err
	}
	return rev, nil
}

// RecordEngineStatus stores an engine's latest OPA status report, replacing
// the previous one.
func (r *DataPolicies) RecordEngineStatus(ctx context.Context, s datapolicy.EngineStatus) error {
	row := model.DataPolicyEngineStatus{
		EngineID:       model.UUID(s.EngineID.String()),
		ReportedAt:     s.ReportedAt.UTC(),
		ActiveRevision: model.Text(truncateRunes(s.ActiveRevision, 64)),
		PolicyDigest:   model.Text(truncateRunes(s.PolicyDigest, 64)),
		Code:           model.Text(truncateRunes(s.Code, 64)),
		Message:        model.Text(truncateRunes(s.Message, 1024)),
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "engine_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"reported_at", "active_revision", "policy_digest", "code", "message"}),
	}).Create(&row).Error
}

// EngineStatus returns one engine's latest OPA status report, or
// datapolicy.ErrNotFound when it never reported.
func (r *DataPolicies) EngineStatus(ctx context.Context, engineID uuid.UUID) (datapolicy.EngineStatus, error) {
	var row model.DataPolicyEngineStatus
	err := r.db.WithContext(ctx).Where("engine_id = ?", engineID.String()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return datapolicy.EngineStatus{}, datapolicy.ErrNotFound
	}
	if err != nil {
		return datapolicy.EngineStatus{}, err
	}
	return datapolicy.EngineStatus{
		EngineID: engineID, ReportedAt: row.ReportedAt.UTC(), ActiveRevision: string(row.ActiveRevision),
		PolicyDigest: string(row.PolicyDigest), Code: string(row.Code), Message: string(row.Message),
	}, nil
}

// ListEngineStatuses returns every engine's latest OPA status report.
func (r *DataPolicies) ListEngineStatuses(ctx context.Context) ([]datapolicy.EngineStatus, error) {
	var rows []model.DataPolicyEngineStatus
	if err := r.db.WithContext(ctx).Order("engine_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]datapolicy.EngineStatus, 0, len(rows))
	for _, row := range rows {
		id, err := uuid.Parse(string(row.EngineID))
		if err != nil {
			return nil, fmt.Errorf("engine status %q: %w", row.EngineID, err)
		}
		out = append(out, datapolicy.EngineStatus{
			EngineID: id, ReportedAt: row.ReportedAt.UTC(), ActiveRevision: string(row.ActiveRevision),
			PolicyDigest: string(row.PolicyDigest), Code: string(row.Code), Message: string(row.Message),
		})
	}
	return out, nil
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// GetRevision returns one revision, or datapolicy.ErrNotFound.
func (r *DataPolicies) GetRevision(ctx context.Context, id uuid.UUID) (datapolicy.Revision, error) {
	var row model.DataPolicyRevision
	err := r.db.WithContext(ctx).Where("id = ?", id.String()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return datapolicy.Revision{}, datapolicy.ErrNotFound
	}
	if err != nil {
		return datapolicy.Revision{}, err
	}
	return fromRevisionRow(row)
}

// ListRevisions returns up to limit revisions, newest first.
func (r *DataPolicies) ListRevisions(ctx context.Context, limit int) ([]datapolicy.Revision, error) {
	var rows []model.DataPolicyRevision
	err := r.db.WithContext(ctx).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "number"}, Desc: true}).
		Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]datapolicy.Revision, 0, len(rows))
	for _, row := range rows {
		rev, err := fromRevisionRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, rev)
	}
	return out, nil
}

func dataPolicyWriteError(err error) error {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return datapolicy.ErrNameTaken
	}
	return err
}

func toDataPolicyRow(p datapolicy.Policy) (model.DataPolicy, error) {
	subjects, err := json.Marshal(p.Subjects)
	if err != nil {
		return model.DataPolicy{}, fmt.Errorf("encode data policy subjects: %w", err)
	}
	return model.DataPolicy{
		ID:             model.UUID(p.ID.String()),
		CatalogID:      model.UUID(p.Target.CatalogID.String()),
		SchemaName:     model.Text(p.Target.Schema),
		TableNameValue: model.Text(p.Target.Table),
		ColumnName:     model.Text(p.Target.Column),
		TagName:        model.Text(p.Target.Tag),
		Name:           model.Text(p.Name),
		Kind:           model.Text(p.Kind),
		Mode:           model.Text(p.Mode),
		Priority:       p.Priority,
		Subjects:       model.JSON(subjects),
		Expression:     p.Expression,
		Template:       model.Text(p.Template),
		ConstantValue:  model.Text(p.ConstantValue),
		KeepCharacters: p.KeepCharacters,
		KeepFrom:       model.Text(p.KeepFrom),
		State:          model.Text(p.State),
		Description:    p.Description,
		Compiled:       p.Compiled,
		Validation:     model.Text(p.Validation),
		InvalidReason:  model.Text(p.InvalidReason),
		InvalidDetail:  model.Text(p.InvalidDetail),
		Version:        p.Version,
		CreatedBy:      model.UUID(p.CreatedBy.String()),
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      p.UpdatedAt,
	}, nil
}

func fromDataPolicyRow(row model.DataPolicy) (datapolicy.Policy, error) {
	var subjects []datapolicy.Subject
	if err := json.Unmarshal(row.Subjects, &subjects); err != nil {
		return datapolicy.Policy{}, fmt.Errorf("decode data policy %s subjects: %w", row.ID, err)
	}
	ids, err := parseUUIDs(string(row.ID), string(row.CatalogID), string(row.CreatedBy))
	if err != nil {
		return datapolicy.Policy{}, fmt.Errorf("data policy %s: %w", row.ID, err)
	}
	return datapolicy.Policy{
		ID:   ids[0],
		Name: string(row.Name),
		Kind: datapolicy.Kind(row.Kind),
		Target: datapolicy.Target{
			CatalogID: ids[1], Schema: string(row.SchemaName), Table: string(row.TableNameValue),
			Column: string(row.ColumnName), Tag: string(row.TagName),
		},
		Mode:           datapolicy.Mode(row.Mode),
		Priority:       row.Priority,
		Subjects:       subjects,
		Expression:     row.Expression,
		Template:       datapolicy.MaskTemplate(row.Template),
		ConstantValue:  string(row.ConstantValue),
		KeepCharacters: row.KeepCharacters,
		KeepFrom:       string(row.KeepFrom),
		State:          datapolicy.State(row.State),
		Description:    row.Description,
		Compiled:       row.Compiled,
		Validation:     datapolicy.Validation(row.Validation),
		InvalidReason:  string(row.InvalidReason),
		InvalidDetail:  string(row.InvalidDetail),
		Version:        row.Version,
		CreatedBy:      ids[2],
		CreatedAt:      row.CreatedAt.UTC(),
		UpdatedAt:      row.UpdatedAt.UTC(),
	}, nil
}

func toRevisionRow(rev datapolicy.Revision) model.DataPolicyRevision {
	return model.DataPolicyRevision{
		ID:        model.UUID(rev.ID.String()),
		Number:    rev.Number,
		Reason:    model.Text(rev.Reason),
		SourceID:  optionalModelUUID(rev.SourceID),
		Content:   string(rev.Content),
		Digest:    model.Text(rev.Digest),
		NotAfter:  rev.NotAfter.UTC(),
		CreatedBy: optionalModelUUID(rev.CreatedBy),
		CreatedAt: rev.CreatedAt,
	}
}

func fromRevisionRow(row model.DataPolicyRevision) (datapolicy.Revision, error) {
	id, err := uuid.Parse(string(row.ID))
	if err != nil {
		return datapolicy.Revision{}, fmt.Errorf("data policy revision id %q: %w", row.ID, err)
	}
	source, err := optionalUUID(row.SourceID)
	if err != nil {
		return datapolicy.Revision{}, fmt.Errorf("data policy revision %s source: %w", row.ID, err)
	}
	createdBy, err := optionalUUID(row.CreatedBy)
	if err != nil {
		return datapolicy.Revision{}, fmt.Errorf("data policy revision %s author: %w", row.ID, err)
	}
	return datapolicy.Revision{
		ID:        id,
		Number:    row.Number,
		Reason:    datapolicy.RevisionReason(row.Reason),
		SourceID:  source,
		Content:   []byte(row.Content),
		Digest:    string(row.Digest),
		NotAfter:  row.NotAfter.UTC(),
		CreatedBy: createdBy,
		CreatedAt: row.CreatedAt.UTC(),
	}, nil
}

func parseUUIDs(values ...string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(values))
	for _, v := range values {
		id, err := uuid.Parse(v)
		if err != nil {
			return nil, fmt.Errorf("uuid %q: %w", v, err)
		}
		out = append(out, id)
	}
	return out, nil
}

func optionalModelUUID(id *uuid.UUID) *model.UUID {
	if id == nil {
		return nil
	}
	v := model.UUID(id.String())
	return &v
}

func optionalUUID(id *model.UUID) (*uuid.UUID, error) {
	if id == nil || *id == "" {
		return nil, nil
	}
	v, err := uuid.Parse(string(*id))
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// ListSubjectSources returns every active account with its teams and the
// identity-provider groups of its latest sign-in, for the bundle's subject
// map (ADR 0028). Suspended accounts are left out.
func (r *DataPolicies) ListSubjectSources(ctx context.Context) ([]datapolicy.SubjectSource, error) {
	var users []model.User
	if err := r.db.WithContext(ctx).Select("id", "email", "kind").
		Where("status = ?", "active").Order("id").Find(&users).Error; err != nil {
		return nil, fmt.Errorf("list active users: %w", err)
	}
	var members []model.TeamMember
	if err := r.db.WithContext(ctx).Select("user_id", "team_id").Find(&members).Error; err != nil {
		return nil, fmt.Errorf("list team members: %w", err)
	}
	var groups []model.UserIDPGroup
	if err := r.db.WithContext(ctx).Find(&groups).Error; err != nil {
		return nil, fmt.Errorf("list identity-provider groups: %w", err)
	}
	teamsOf := map[model.UUID][]string{}
	for _, m := range members {
		teamsOf[m.UserID] = append(teamsOf[m.UserID], string(m.TeamID))
	}
	groupsOf := map[model.UUID][]string{}
	for _, g := range groups {
		groupsOf[g.UserID] = append(groupsOf[g.UserID], string(g.Name))
	}
	out := make([]datapolicy.SubjectSource, 0, len(users))
	for _, u := range users {
		out = append(out, datapolicy.SubjectSource{
			UserID:         PGUUID(string(u.ID)),
			Email:          string(u.Email),
			ServiceAccount: u.Kind == "service_account",
			Teams:          teamsOf[u.ID],
			Groups:         groupsOf[u.ID],
		})
	}
	return out, nil
}

// TeamsOfUser lists the ids of the teams an account belongs to, sorted.
func (r *DataPolicies) TeamsOfUser(ctx context.Context, userID uuid.UUID) ([]string, error) {
	var members []model.TeamMember
	if err := r.db.WithContext(ctx).Select("team_id").
		Where("user_id = ?", userID.String()).Order("team_id").Find(&members).Error; err != nil {
		return nil, fmt.Errorf("list the teams of a user: %w", err)
	}
	out := make([]string, 0, len(members))
	for _, m := range members {
		out = append(out, string(m.TeamID))
	}
	return out, nil
}

// ListCatalogColumns returns every column of the given catalogs with its type
// and its tags (ADR 0033), keyed by catalog id: schema → table → column name →
// Column. Names are lowercase, as Trino resolves them. Untagged columns are
// included with nil tags; a tag value Baleia cannot read counts as no tags, so
// a mask for columns with no tags still covers the column. The tables and
// columns are read in one repeatable-read transaction, so a concurrent
// metadata sync cannot mix two states. Two tables whose namespaces collapse to
// one schema-and-table key keep the union of tags, and keep a type only when
// both agree (a template then falls back to NULL instead of guessing).
func (r *DataPolicies) ListCatalogColumns(ctx context.Context, catalogIDs []uuid.UUID) (map[string]datapolicy.CatalogColumns, error) {
	if len(catalogIDs) == 0 {
		return map[string]datapolicy.CatalogColumns{}, nil
	}
	out := map[string]datapolicy.CatalogColumns{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var tables []model.MetadataTable
		if err := tx.Where("removed_at IS NULL AND catalog_id IN ?", catalogIDs).Find(&tables).Error; err != nil {
			return fmt.Errorf("list metadata tables: %w", err)
		}
		if len(tables) == 0 {
			return nil
		}
		ids := make([]string, len(tables))
		propsByTable := make(map[model.UUID]map[string]string, len(tables))
		for i, t := range tables {
			ids[i] = string(t.ID)
			var props map[string]string
			if len(t.Properties) > 0 {
				_ = json.Unmarshal(t.Properties, &props)
			}
			propsByTable[t.ID] = props
		}
		var columns []model.MetadataColumn
		if err := inChunks(ids, func(chunk []string) error {
			var batch []model.MetadataColumn
			if err := tx.Where("table_id IN ?", chunk).Find(&batch).Error; err != nil {
				return err
			}
			columns = append(columns, batch...)
			return nil
		}); err != nil {
			return fmt.Errorf("list metadata columns: %w", err)
		}
		colsByTable := make(map[model.UUID][]model.MetadataColumn, len(tables))
		for _, c := range columns {
			colsByTable[c.TableID] = append(colsByTable[c.TableID], c)
		}
		for _, t := range tables {
			props := propsByTable[t.ID]
			// Trino resolves names in lowercase, so the keys are lowercase too,
			// whatever case the catalog stored.
			schema := strings.ToLower(strings.Join(t.Namespace, "."))
			table := strings.ToLower(string(t.Name))
			catalog := string(t.CatalogID)
			for _, c := range colsByTable[t.ID] {
				var tags []string
				if c.ColumnID != nil {
					if parsed, err := datapolicy.ColumnTags(props, *c.ColumnID); err == nil {
						tags = parsed
					}
				}
				if out[catalog] == nil {
					out[catalog] = datapolicy.CatalogColumns{}
				}
				if out[catalog][schema] == nil {
					out[catalog][schema] = map[string]map[string]datapolicy.Column{}
				}
				if out[catalog][schema][table] == nil {
					out[catalog][schema][table] = map[string]datapolicy.Column{}
				}
				column := strings.ToLower(string(c.Name))
				col := datapolicy.Column{Tags: tags, TypeSystem: c.TypeSystem, NativeType: c.NativeType}
				if existing, seen := out[catalog][schema][table][column]; seen {
					merged, err := datapolicy.NormalizeTags(append(slices.Clone(existing.Tags), tags...))
					if err != nil {
						return fmt.Errorf("merge tags of %s.%s.%s: %w", schema, t.Name, c.Name, err)
					}
					col.Tags = merged
					if existing.TypeSystem != col.TypeSystem || existing.NativeType != col.NativeType {
						col.TypeSystem, col.NativeType = "", ""
					}
				}
				out[catalog][schema][table][column] = col
			}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListColumnTags returns the column tags of the given catalogs, keyed by
// catalog id: catalog → schema → table → column name → tags (ADR 0033). A tag
// value Baleia cannot read is left out, so an unreadable value never reaches
// the bundle. The tables and columns are read in one repeatable-read
// transaction, so a concurrent metadata sync cannot mix two states. Only the
// columns of tables whose properties carry a tag.column. key are loaded. Two
// tables whose namespaces collapse to one schema-and-table key keep both sets
// of tags.
func (r *DataPolicies) ListColumnTags(ctx context.Context, catalogIDs []uuid.UUID) (map[string]map[string]map[string]map[string][]string, error) {
	if len(catalogIDs) == 0 {
		return map[string]map[string]map[string]map[string][]string{}, nil
	}
	out := map[string]map[string]map[string]map[string][]string{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var tables []model.MetadataTable
		if err := tx.Where("removed_at IS NULL AND catalog_id IN ?", catalogIDs).Find(&tables).Error; err != nil {
			return fmt.Errorf("list metadata tables: %w", err)
		}
		tagged := make([]model.UUID, 0, len(tables))
		propsByTable := make(map[model.UUID]map[string]string, len(tables))
		for _, t := range tables {
			var props map[string]string
			if len(t.Properties) > 0 {
				_ = json.Unmarshal(t.Properties, &props)
			}
			propsByTable[t.ID] = props
			for k := range props {
				if strings.HasPrefix(k, db.TablePropTagColumnPrefix) {
					tagged = append(tagged, t.ID)
					break
				}
			}
		}
		var columns []model.MetadataColumn
		if len(tagged) > 0 {
			ids := make([]string, len(tagged))
			for i, id := range tagged {
				ids[i] = string(id)
			}
			if err := inChunks(ids, func(chunk []string) error {
				var batch []model.MetadataColumn
				if err := tx.Where("table_id IN ?", chunk).Find(&batch).Error; err != nil {
					return err
				}
				columns = append(columns, batch...)
				return nil
			}); err != nil {
				return fmt.Errorf("list metadata columns: %w", err)
			}
		}
		colsByTable := make(map[model.UUID][]model.MetadataColumn, len(tagged))
		for _, c := range columns {
			colsByTable[c.TableID] = append(colsByTable[c.TableID], c)
		}
		for _, t := range tables {
			props := propsByTable[t.ID]
			// Trino resolves names in lowercase, so the data.tags keys are
			// lowercase too, whatever case the catalog stored.
			schema := strings.ToLower(strings.Join(t.Namespace, "."))
			table := strings.ToLower(string(t.Name))
			for _, c := range colsByTable[t.ID] {
				if c.ColumnID == nil {
					continue // a column without an id cannot carry tags
				}
				tags, err := datapolicy.ColumnTags(props, *c.ColumnID)
				if err != nil || len(tags) == 0 {
					continue
				}
				catalog := string(t.CatalogID)
				if out[catalog] == nil {
					out[catalog] = map[string]map[string]map[string][]string{}
				}
				if out[catalog][schema] == nil {
					out[catalog][schema] = map[string]map[string][]string{}
				}
				if out[catalog][schema][table] == nil {
					out[catalog][schema][table] = map[string][]string{}
				}
				column := strings.ToLower(string(c.Name))
				merged, err := datapolicy.NormalizeTags(append(out[catalog][schema][table][column], tags...))
				if err != nil {
					return fmt.Errorf("merge tags of %s.%s.%s: %w", schema, t.Name, c.Name, err)
				}
				out[catalog][schema][table][column] = merged
			}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ColumnTagsForTable returns a table's column tags by column name, from its
// stored properties (ADR 0033); a tag value Baleia cannot read is left out.
func (r *DataPolicies) ColumnTagsForTable(ctx context.Context, tableID db.UUID) (map[string][]string, error) {
	var table model.MetadataTable
	if err := r.db.WithContext(ctx).Where("id = ?", UUIDString(tableID)).First(&table).Error; err != nil {
		return nil, err
	}
	var cols []model.MetadataColumn
	if err := r.db.WithContext(ctx).Where("table_id = ?", UUIDString(tableID)).Find(&cols).Error; err != nil {
		return nil, err
	}
	var props map[string]string
	if len(table.Properties) > 0 {
		_ = json.Unmarshal(table.Properties, &props)
	}
	out := map[string][]string{}
	for _, c := range cols {
		if c.ColumnID == nil {
			continue
		}
		tags, err := datapolicy.ColumnTags(props, *c.ColumnID)
		if err != nil || len(tags) == 0 {
			continue
		}
		// Trino resolves names in lowercase, so the data.tags keys are too.
		column := strings.ToLower(string(c.Name))
		merged, err := datapolicy.NormalizeTags(append(out[column], tags...))
		if err != nil {
			return nil, fmt.Errorf("merge tags of %s: %w", column, err)
		}
		out[column] = merged
	}
	return out, nil
}

// SetMetadataTableTagProperties merges the given tag properties into a table's
// stored properties (ADR 0033), so a read right after a write shows the new
// tags without waiting for the next metadata sync. The read and write hold the
// table's row lock in one transaction, so two concurrent writes to different
// columns keep both updates instead of the second replacing the first. The
// stored ETag is dropped, so the next sync reloads the table instead of
// answering 304 and leaving this out-of-band update in place.
func (r *DataPolicies) SetMetadataTableTagProperties(ctx context.Context, tableID db.UUID, set map[string]string, remove []string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var table model.MetadataTable
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("id = ?", UUIDString(tableID)).First(&table).Error; err != nil {
			return fmt.Errorf("read the stored table: %w", err)
		}
		props := map[string]string{}
		if len(table.Properties) > 0 {
			if err := json.Unmarshal(table.Properties, &props); err != nil {
				return fmt.Errorf("read the stored properties of %s: %w", tableID, err)
			}
		}
		for k, v := range set {
			props[k] = v
		}
		for _, k := range remove {
			delete(props, k)
		}
		// The write happened outside the sync, so the stored ETag no longer
		// matches the catalog's: drop it so the next sync reloads and rewrites
		// the row instead of trusting a stale 304.
		delete(props, "etag")
		raw, err := json.Marshal(props)
		if err != nil {
			return fmt.Errorf("encode the stored properties: %w", err)
		}
		return tx.Model(&model.MetadataTable{}).Where("id = ?", UUIDString(tableID)).Update("properties", raw).Error
	})
}
